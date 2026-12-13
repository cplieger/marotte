package kiro

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/signin"
)

func TestEndpointsFor_EachPartitionsHosts(t *testing.T) {
	const (
		awsUSEast = "https://management.us-east-1.kiro.dev"
		awsEU     = "https://management.eu-central-1.kiro.dev"
		isofSouth = "https://kiro-management.us-isof-south-1.csp.hci.ic.gov"
		isofEast  = "https://kiro-management.us-isof-east-1.csp.hci.ic.gov"
		govEast   = "https://management.us-gov-east-1.kiro.dev"
		govWest   = "https://management.us-gov-west-1.kiro.dev"
		isoEast   = "https://kiro-management.us-iso-east-1.c2s.ic.gov"
		isobEast  = "https://kiro-management.us-isob-east-1.sc2s.sgov.gov"
	)
	profileHosts := map[string][]string{
		"us-east-1": {awsUSEast, awsEU}, "eu-central-1": {awsEU, awsUSEast}, "eu-west-1": {awsUSEast, awsEU},
		"us-gov-east-1": {govEast, govWest}, "us-gov-west-1": {govWest, govEast},
		"us-iso-east-1": {isoEast}, "us-iso-west-1": {isoEast}, "us-isob-east-1": {isobEast},
		"us-isof-east-1": {isofEast, isofSouth}, "us-isof-west-1": {isofSouth, isofEast},
	}
	for _, tc := range []struct {
		region     string
		oidc       string
		management string
	}{
		{region: "us-east-1", oidc: "https://oidc.us-east-1.amazonaws.com", management: "https://management.us-east-1.kiro.dev"},
		{region: "eu-central-1", oidc: "https://oidc.eu-central-1.amazonaws.com", management: "https://management.eu-central-1.kiro.dev"},
		{region: "eu-west-1", oidc: "https://oidc.eu-west-1.amazonaws.com", management: "https://management.us-east-1.kiro.dev"},
		{region: "us-gov-east-1", oidc: "https://oidc.us-gov-east-1.amazonaws.com", management: "https://management.us-gov-east-1.kiro.dev"},
		{region: "us-gov-west-1", oidc: "https://oidc.us-gov-west-1.amazonaws.com", management: "https://management.us-gov-west-1.kiro.dev"},
		{region: "us-iso-east-1", oidc: "https://oidc.us-iso-east-1.c2s.ic.gov", management: "https://kiro-management.us-iso-east-1.c2s.ic.gov"},
		{region: "us-iso-west-1", oidc: "https://oidc.us-iso-west-1.c2s.ic.gov", management: "https://kiro-management.us-iso-east-1.c2s.ic.gov"},
		{region: "us-isob-east-1", oidc: "https://oidc.us-isob-east-1.sc2s.sgov.gov", management: "https://kiro-management.us-isob-east-1.sc2s.sgov.gov"},
		{region: "us-isof-east-1", oidc: "https://oidc.us-isof-east-1.csp.hci.ic.gov", management: "https://kiro-management.us-isof-east-1.csp.hci.ic.gov"},
		{region: "us-isof-west-1", oidc: "https://oidc.us-isof-west-1.csp.hci.ic.gov", management: "https://kiro-management.us-isof-south-1.csp.hci.ic.gov"},
	} {
		t.Run(tc.region, func(t *testing.T) {
			ep, err := endpointsFor(tc.region)
			if err != nil {
				t.Fatalf("endpointsFor = %v", err)
			}
			if ep.oidc != tc.oidc {
				t.Errorf("oidc = %q, want %q", ep.oidc, tc.oidc)
			}
			if ep.management != tc.management {
				t.Errorf("management = %q, want %q", ep.management, tc.management)
			}
			if want := profileHosts[tc.region]; !slices.Equal(ep.profileHosts, want) {
				t.Errorf("profileHosts = %v, want %v", ep.profileHosts, want)
			}
		})
	}
}

func TestPartitions_EveryAWSPartitionIsKnown(t *testing.T) {
	var names []string
	for _, p := range partitions {
		names = append(names, p.name)
	}
	want := []string{"aws", "aws-cn", "aws-eusc", "aws-iso", "aws-iso-b", "aws-iso-e", "aws-iso-f", "aws-us-gov"}
	if !slices.Equal(names, want) {
		t.Errorf("partitions = %v, want the SDK's %v", names, want)
	}
}

func TestPartitions_EveryServedPartitionHasItsHosts(t *testing.T) {
	for _, p := range partitions {
		if p.management == nil {
			continue
		}
		if p.dnsSuffix == "" {
			t.Errorf("the %s partition has no DNS suffix", p.name)
		}
		if p.management[p.fallback] == "" {
			t.Errorf("the %s partition falls back to %q, which has no control plane", p.name, p.fallback)
		}
	}
}

func TestEndpointsFor_RefusesARegionOfAPartitionKiroIsNotOfferedIn(t *testing.T) {
	for _, tc := range []struct{ region, partition string }{
		{region: "cn-north-1", partition: "aws-cn"},
		{region: "cn-northwest-1", partition: "aws-cn"},
		{region: "eusc-de-east-1", partition: "aws-eusc"},
		{region: "eu-isoe-west-1", partition: "aws-iso-e"},
	} {
		t.Run(tc.region, func(t *testing.T) {
			_, err := endpointsFor(tc.region)
			if !errors.Is(err, signin.ErrInvalidParams) || !errors.Is(err, errPartitionUnserved) {
				t.Fatalf("endpointsFor = %v, want ErrInvalidParams and errPartitionUnserved", err)
			}
			want := "marotte cannot sign in to Kiro in this region: Kiro is not offered in the AWS partition " + tc.partition + "."
			if fe, ok := errors.AsType[*signin.FailureError](err); !ok || fe.Text != want {
				t.Errorf("error = %v, want the text %q", err, want)
			}
		})
	}
}

func TestEndpointsFor_RefusesAnUnknownRegion(t *testing.T) {
	for _, region := range []string{
		"xx-east-1", "eusc-fr-east-1", "eu-CENTRAL-1", "us-west_2-1", "us-east-1.example.com", "--region", "",
		"us-east-1\nforged", "us-" + strings.Repeat("a", maxRegionBytes) + "-1",
	} {
		t.Run(region, func(t *testing.T) {
			_, err := endpointsFor(region)
			if !errors.Is(err, signin.ErrInvalidParams) || !errors.Is(err, errUnknownRegion) {
				t.Fatalf("endpointsFor = %v, want ErrInvalidParams and errUnknownRegion", err)
			}
			fe, ok := errors.AsType[*signin.FailureError](err)
			if !ok || fe.Text != "marotte cannot sign in to Kiro in this region: it is not a known AWS region." {
				t.Errorf("error = %v, want the fixed user text", err)
			}
		})
	}
}

func TestBegin_ARefusedRegionSendsNoRequest(t *testing.T) {
	for _, tc := range []struct{ region, text string }{
		{region: "xx-east-1", text: "marotte cannot sign in to Kiro in this region: it is not a known AWS region."},
		{region: "cn-north-1", text: "marotte cannot sign in to Kiro in this region: Kiro is not offered in the AWS partition aws-cn."},
	} {
		t.Run(tc.region, func(t *testing.T) {
			aws := newFakeAWS(t, "alice")
			_, err := backendFor(aws).Begin(t.Context(), signin.FlowParams{Flow: signin.FlowDevice, StartURL: "https://d-1.awsapps.com/start", Region: tc.region})
			if fe, ok := errors.AsType[*signin.FailureError](err); !ok || fe.Text != tc.text {
				t.Errorf("Begin = %v, want the region refusal", err)
			}
			if n := len(aws.served()); n != 0 {
				t.Errorf("calls = %d, want none for a refused region", n)
			}
		})
	}
}

func TestDecodeRecord_RefusesARefusedRegion(t *testing.T) {
	r := testRecord(providerBuilderID, "")
	r.Region = "cn-north-1"
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeRecord(signin.Credential{Data: data}); !errors.Is(err, signin.ErrInvalidParams) {
		t.Errorf("decodeRecord = %v, want the region refused", err)
	}
}

// TestBackend_TheSignInAndItsRenewalUseTheRecordsRegion: the device flow, the profile lookup and a
// later renewal take their hosts from the region the portal named, the governance and email reads from the profile's.
func TestBackend_TheSignInAndItsRenewalUseTheRecordsRegion(t *testing.T) {
	aws := newFakeAWS(t, "alice")
	b := backendFor(aws)
	served := b.resolve
	var asked []string
	b.resolve = func(region string) (endpoints, error) {
		asked = append(asked, region)
		return served(region)
	}
	r, err := signInDirect(t, b, idcParams)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Refresh(t.Context(), credOf(t, r)); err != nil {
		t.Fatal(err)
	}
	if want := []string{"eu-west-1", "us-east-1", "us-east-1", "eu-west-1"}; !slices.Equal(asked, want) {
		t.Errorf("regions resolved = %v, want %v", asked, want)
	}
}

// TestBackend_EachRequestGoesToItsOwnHost: the device and refresh grants, which carry the client
// secret and the refresh token, reach only the SSO-OIDC host, and the profile and email lookups
// only the control plane.
func TestBackend_EachRequestGoesToItsOwnHost(t *testing.T) {
	aws := newFakeAWS(t, "alice")
	b := backendFor(aws)
	r, err := signInDirect(t, b, idcParams)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Refresh(t.Context(), credOf(t, r)); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"/client/register": hostOIDC, "/device_authorization": hostOIDC, "/token": hostOIDC,
		"/": hostManagement, "/Get-Usage-Limits": hostManagement,
	}
	seen := map[string]bool{}
	for _, c := range aws.served() {
		if c.host != want[c.path] {
			t.Errorf("%s went to the %q host, want %q", c.path, c.host, want[c.path])
		}
		seen[c.path] = true
	}
	for path := range want {
		if !seen[path] {
			t.Errorf("no request to %s", path)
		}
	}
}
