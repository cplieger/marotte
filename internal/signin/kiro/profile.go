package kiro

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cplieger/go/httpclient/v2"
)

const (
	listProfilesTarget = "AmazonCodeWhispererService.ListAvailableProfiles"
	maxProfiles        = 10
	// maxProfilePages and maxListedProfiles bound what a control plane can make a sign-in hold; a list cut by either
	// fails the lookup, since a choice over part of the account's profiles is no choice.
	maxProfilePages   = 20
	maxListedProfiles = 100
	emailTimeout      = 10 * time.Second
)

// User text for the profile lookup's failures (IAM Identity Center only).
const (
	textNoProfile          = "This account has no Kiro profile marotte can use."
	textProfileUnreachable = "marotte could not reach Kiro to look up this account's profile. Try again."
)

type profile struct {
	Arn           string `json:"arn"`
	ProfileName   string `json:"profileName"`
	OptInFeatures struct {
		DeviceCodeSignIn struct {
			Toggle string `json:"toggle"`
		} `json:"deviceCodeSignIn"`
	} `json:"optInFeatures"`
}

// errNoProfile is every control plane answering with no usable profile.
var errNoProfile = errors.New("kiro: the account has no Kiro profile")

// listProfiles reads every page of the account's profiles from each host, in host order, keeping the first entry of
// each ARN. Any host failing fails the list.
func (b *Backend) listProfiles(ctx context.Context, hosts []string, accessToken string) ([]profile, error) {
	var out []profile
	seen := map[string]bool{}
	for _, host := range hosts {
		var err error
		if out, err = b.appendHostProfiles(ctx, host, accessToken, seen, out); err != nil {
			return nil, err
		}
	}
	if len(out) == 0 {
		return nil, errNoProfile
	}
	return out, nil
}

// appendHostProfiles appends every page of host's profiles whose ARN seen lacks to out, marking each in seen.
func (b *Backend) appendHostProfiles(
	ctx context.Context, host, accessToken string, seen map[string]bool, out []profile,
) ([]profile, error) {
	token := ""
	for range maxProfilePages {
		profiles, next, err := b.profilePage(ctx, host, accessToken, token)
		if err != nil {
			return nil, err
		}
		for _, p := range profiles {
			if !seen[p.Arn] {
				seen[p.Arn] = true
				out = append(out, p)
			}
		}
		if len(out) > maxListedProfiles {
			return nil, fmt.Errorf("kiro: the account lists more than %d profiles", maxListedProfiles)
		}
		if next == "" {
			return out, nil
		}
		token = next
	}
	return nil, fmt.Errorf("kiro: the control plane's profile list did not end within %d pages", maxProfilePages)
}

// profilePage asks one host for the page after nextToken ("" for the first).
func (b *Backend) profilePage(ctx context.Context, host, accessToken, nextToken string) ([]profile, string, error) {
	q := map[string]any{"maxResults": maxProfiles}
	if nextToken != "" {
		q["nextToken"] = nextToken
	}
	body, err := json.Marshal(q)
	if err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, host+"/", bytes.NewReader(body))
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Content-Type", "application/x-amz-json-1.0")
	req.Header.Set("X-Amz-Target", listProfilesTarget)
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := b.do(req)
	if err != nil {
		return nil, "", err
	}
	if resp.status != http.StatusOK {
		return nil, "", fmt.Errorf("kiro: the control plane answered %d", resp.status)
	}
	return decodeProfiles(resp.body)
}

// profileRegion is the region an ARN names (arn:partition:service:region:account:resource), "" when it names none.
func profileRegion(arn string) string {
	parts := strings.SplitN(arn, ":", 5)
	if len(parts) < 5 || parts[0] != "arn" {
		return ""
	}
	return parts[3]
}

// decodeProfiles keeps the entries with a displayable ARN, dropping a name that is not displayable, and returns
// the page's nextToken.
func decodeProfiles(body []byte) ([]profile, string, error) {
	var out struct {
		NextToken string    `json:"nextToken"`
		Profiles  []profile `json:"profiles"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, "", fmt.Errorf("kiro: the profile list: %w", err)
	}
	kept := make([]profile, 0, len(out.Profiles))
	for _, p := range out.Profiles {
		if p.Arn == "" || !displayable(p.Arn, maxStartURLBytes) {
			continue
		}
		if !displayable(p.ProfileName, maxProfileNameBytes) {
			p.ProfileName = ""
		}
		kept = append(kept, p)
	}
	return kept, out.NextToken, nil
}

// readEmail asks the control plane for the account's email with the sign-in's own token. Anything
// but a displayable address is "" and one WARN naming the status, never the body.
func (b *Backend) readEmail(ctx context.Context, management, accessToken, profileArn string) string {
	ctx, cancel := context.WithTimeout(ctx, b.emailTimeout)
	defer cancel()
	q := url.Values{"isEmailRequired": {"true"}, "profileArn": {profileArn}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, management+"/Get-Usage-Limits?"+q.Encode(), http.NoBody)
	if err != nil {
		slog.Warn("sign-in: the account email could not be read", "error", httpclient.LogSafeError(err))
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	resp, err := b.do(req)
	if err != nil {
		slog.Warn("sign-in: the account email could not be read", "error", err)
		return ""
	}
	if resp.status != http.StatusOK {
		slog.Warn("sign-in: the account email could not be read", "status", resp.status)
		return ""
	}
	email, ok := decodeEmail(resp.body)
	if !ok {
		slog.Warn("sign-in: the account email could not be read", "status", resp.status, "reason", "no displayable email in the answer")
	}
	return email
}

func decodeEmail(body []byte) (string, bool) {
	var out struct {
		UserInfo struct {
			Email string `json:"email"`
		} `json:"userInfo"`
	}
	if json.Unmarshal(body, &out) != nil {
		return "", false
	}
	e := out.UserInfo.Email
	if e == "" || !displayable(e, maxEmailBytes) {
		return "", false
	}
	return e, true
}
