package sshhosts

import (
	"errors"
	"net/netip"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cplieger/go/core/urlform"
)

// Every value here is interpolated into ssh_config or an argv, so each rule admits no whitespace, quote, '#',
// '%' (ssh token expansion), '*', '?', '!' (patterns) or leading '-' (an option).
var (
	// aliasRE is lowercase so an alias has one spelling: ssh matches Host patterns case-sensitively.
	aliasRE   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)
	labelRE   = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	userRE    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,31}$`)
	keyNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	// fingerprintRE is ssh-keygen -l's SHA256 form: unpadded base64 of 32 bytes.
	fingerprintRE  = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`)
	numericLabelRE = regexp.MustCompile(`^(0[xX][0-9A-Fa-f]*|\d+)$`)
	// plainTokenRE bounds a ProxyJump or HostKeyAlias value to one name: ',' would make it a list, '@' and ':' a
	// user or port.
	plainTokenRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,254}$`)
	// dirRE keeps the SSH directory's path literal inside an IdentityFile line.
	dirRE = regexp.MustCompile(`^/[A-Za-z0-9._/+-]*$`)
)

// reservedNames are the files ssh itself reads from the SSH directory, which a key pair must never shadow.
var reservedNames = map[string]bool{
	"config": true, "config.d": true, "known_hosts": true, "known_hosts2": true, "known_hosts.old": true,
	"authorized_keys": true, "authorized_keys2": true, "allowed_signers": true, "environment": true, "rc": true,
}

// reservedJump is the ProxyJump value ssh_config(5) reads as no jump, in any case, so it can name no host.
const reservedJump = "none"

var errNoneReserved = errors.New("none is reserved by ssh")

const (
	maxHostNameBytes = 253
	maxNoteRunes     = 200
)

func validAlias(s string) error {
	switch {
	case !aliasRE.MatchString(s):
		return errors.New("use 1 to 63 lowercase letters, digits, '.', '_' or '-', starting with a letter or digit")
	case s == reservedJump:
		return errNoneReserved
	}
	return nil
}

// parseHostName returns s in the form written to ssh_config: an IP address in netip's canonical spelling or a
// lowercased DNS name.
func parseHostName(s string) (string, error) {
	if addr, err := netip.ParseAddr(s); err == nil {
		if addr.Zone() != "" {
			return "", errors.New("an IPv6 zone is not allowed")
		}
		return addr.String(), nil
	}
	if s == "" || len(s) > maxHostNameBytes {
		return "", errors.New("enter a host name of at most 253 characters or an IP address")
	}
	labels := strings.Split(s, ".")
	for _, l := range labels {
		if !labelRE.MatchString(l) {
			return "", errors.New("not a valid host name or IP address")
		}
	}
	// getaddrinfo reads a name whose last label is decimal or 0x-hex as an inet_aton address ("010.0.0.1" is
	// 8.0.0.1, "0x7f000001" is 127.0.0.1); an all-digit last label is no DNS name either (RFC 3696 §2).
	if numericLabelRE.MatchString(labels[len(labels)-1]) {
		return "", errors.New("not a valid host name or IP address")
	}
	return urlform.FoldHostASCII(s), nil
}

func validUser(s string) error {
	if !userRE.MatchString(s) {
		return errors.New("use 1 to 32 letters, digits, '.', '_' or '-', not starting with '.' or '-'")
	}
	return nil
}

func validPort(p int) error {
	if p < 1 || p > 65535 {
		return errors.New("use a port from 1 to 65535")
	}
	return nil
}

func validKeyName(s string) error {
	switch {
	case !keyNameRE.MatchString(s):
		return errors.New("use 1 to 64 letters, digits, '.', '_' or '-', starting with a letter or digit")
	case strings.HasSuffix(s, ".pub"):
		return errors.New("must not end in .pub")
	case reservedNames[s]:
		return errors.New("is a file ssh uses for something else")
	}
	return nil
}

func validNote(s string) error {
	if !utf8.ValidString(s) {
		return errors.New("not valid UTF-8")
	}
	if utf8.RuneCountInString(s) > maxNoteRunes {
		return errors.New("use at most 200 characters")
	}
	for _, r := range s {
		if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) {
			return errors.New("must be one line with no control or formatting characters")
		}
	}
	return nil
}

func validFingerprint(s string) error {
	if !fingerprintRE.MatchString(s) {
		return errors.New("not a SHA256 key fingerprint")
	}
	return nil
}
