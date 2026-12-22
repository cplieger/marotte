package kiro

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/cplieger/go/httpclient/v2"
	"golang.org/x/sync/errgroup"
)

const (
	enterpriseManagementTarget = "KiroControlPlaneBearerService.GetEffectiveEnterpriseManagementResourceWithToken"
	deviceCodeSettingKey       = "device_code_sign_in.enabled"
	governanceTimeout          = 10 * time.Second
	governanceReads            = 8
	textDeviceCodeClosed       = "Your organization has disabled device flow sign-in for every Kiro profile of this account, and marotte signs in only with a device code."
)

// openToDeviceCode keeps the profiles whose administrator allows device-code sign-in, as kiro-cli 3.10.2's login does
// (api_client/profile.rs): each profile's Enterprise Management setting decides, and the profile's own
// optInFeatures.deviceCodeSignIn toggle decides when that read fails or configures no single valid setting.
func (b *Backend) openToDeviceCode(ctx context.Context, profiles []profile, ep endpoints, accessToken string) []profile {
	enabled := make([]bool, len(profiles))
	var g errgroup.Group
	g.SetLimit(governanceReads)
	for i, p := range profiles {
		management := b.profileManagement(p.Arn, ep)
		g.Go(func() error {
			on, decided := b.governedDeviceCode(ctx, management, accessToken, p.Arn)
			enabled[i] = on || !decided && p.OptInFeatures.DeviceCodeSignIn.Toggle != "OFF"
			return nil
		})
	}
	_ = g.Wait()
	open := make([]profile, 0, len(profiles))
	for i, p := range profiles {
		if enabled[i] {
			open = append(open, p)
		}
	}
	return open
}

// governedDeviceCode is the profile's Enterprise Management device-code setting, decided false when there is none.
func (b *Backend) governedDeviceCode(ctx context.Context, management, accessToken, profileArn string) (enabled, decided bool) {
	ctx, cancel := context.WithTimeout(ctx, governanceTimeout)
	defer cancel()
	body, err := json.Marshal(map[string]string{"profileArn": profileArn, "clientSurface": "CLI"})
	if err != nil {
		return false, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, management+"/", bytes.NewReader(body))
	if err != nil {
		slog.Warn("sign-in: the device-code governance read failed; using the profile's own setting", "error", httpclient.LogSafeError(err))
		return false, false
	}
	req.Header.Set("Content-Type", "application/x-amz-json-1.0")
	req.Header.Set("X-Amz-Target", enterpriseManagementTarget)
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := b.do(req)
	if err != nil {
		slog.Warn("sign-in: the device-code governance read failed; using the profile's own setting", "error", err)
		return false, false
	}
	if resp.status != http.StatusOK {
		slog.Warn("sign-in: the device-code governance read failed; using the profile's own setting", "status", resp.status)
		return false, false
	}
	return deviceCodeSetting(resp.body)
}

// deviceCodeSetting reads an ENABLED answer's one device-code setting, a JSON boolean; any other answer, a repeated
// setting or another value decides nothing.
func deviceCodeSetting(body []byte) (enabled, decided bool) {
	var out struct {
		Body *struct {
			Configuration []struct {
				Key   string `json:"key"`
				Value string `json:"value"`
			} `json:"configuration"`
		} `json:"body"`
		Status string `json:"enterpriseManagementStatus"`
	}
	if json.Unmarshal(body, &out) != nil || out.Status != "ENABLED" || out.Body == nil {
		return false, false
	}
	var values []string
	for _, c := range out.Body.Configuration {
		if c.Key == deviceCodeSettingKey {
			values = append(values, c.Value)
		}
	}
	if len(values) != 1 {
		return false, false
	}
	switch strings.Trim(values[0], " \t\n\r") {
	case "true":
		return true, true
	case "false":
		return false, true
	default:
		return false, false
	}
}
