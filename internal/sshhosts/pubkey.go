package sshhosts

import (
	"bytes"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/binary"
	"strings"
)

// parsePublicKey reads a "type base64 [comment]" line whose blob is a whole public key of that type: every field
// RFC 4253 §6.6, RFC 5656 §3.1, RFC 8709 §4 or OpenSSH's PROTOCOL.u2f names, well-formed, and no byte left over.
func parsePublicKey(line string) (typ string, blob []byte, ok bool) {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return "", nil, false
	}
	blob, err := base64.StdEncoding.DecodeString(fields[1])
	if err != nil {
		return "", nil, false
	}
	r := wireReader{b: blob}
	if name, ok := r.str(); !ok || string(name) != fields[0] {
		return "", nil, false
	}
	if !r.keyBody(fields[0]) || len(r.b) != 0 {
		return "", nil, false
	}
	return fields[0], blob, true
}

// wireReader consumes RFC 4251 §5 fields from b.
type wireReader struct{ b []byte }

func (r *wireReader) str() ([]byte, bool) {
	if len(r.b) < 4 {
		return nil, false
	}
	n := int64(binary.BigEndian.Uint32(r.b))
	if int64(len(r.b)-4) < n {
		return nil, false
	}
	s := r.b[4 : 4+n]
	r.b = r.b[4+n:]
	return s, true
}

// positiveMpint reads an mpint that is greater than zero and has no redundant leading zero byte (RFC 4251 §5).
func (r *wireReader) positiveMpint() bool {
	m, ok := r.str()
	switch {
	case !ok, len(m) == 0, m[0]&0x80 != 0:
		return false
	case m[0] == 0:
		return len(m) > 1 && m[1]&0x80 != 0
	}
	return true
}

// skApplication reads PROTOCOL.u2f's application, which OpenSSH reads as a C string.
func (r *wireReader) skApplication() bool {
	app, ok := r.str()
	return ok && bytes.IndexByte(app, 0) < 0
}

var ecdsaCurves = map[string]ecdh.Curve{"nistp256": ecdh.P256(), "nistp384": ecdh.P384(), "nistp521": ecdh.P521()}

// ecdsaPoint reads the curve name, which must be want, and an uncompressed point on that curve.
func (r *wireReader) ecdsaPoint(want string) bool {
	curve, ok := r.str()
	if !ok || string(curve) != want {
		return false
	}
	q, ok := r.str()
	if !ok {
		return false
	}
	_, err := ecdsaCurves[want].NewPublicKey(q)
	return err == nil
}

func (r *wireReader) ed25519Key() bool {
	k, ok := r.str()
	return ok && len(k) == 32
}

// keyBody reads the fields after the type name for typ; an unknown type is refused.
func (r *wireReader) keyBody(typ string) bool {
	switch typ {
	case "ssh-ed25519":
		return r.ed25519Key()
	case "sk-ssh-ed25519@openssh.com":
		return r.ed25519Key() && r.skApplication()
	case "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521":
		return r.ecdsaPoint(strings.TrimPrefix(typ, "ecdsa-sha2-"))
	case "sk-ecdsa-sha2-nistp256@openssh.com":
		return r.ecdsaPoint("nistp256") && r.skApplication()
	case "ssh-rsa":
		// e, then n (RFC 4253 §6.6).
		if !r.positiveMpint() {
			return false
		}
		return r.positiveMpint()
	}
	return false
}
