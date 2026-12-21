package security

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
)

const hmacDomainPrefix = "onepace-debrid:url-sig:"

func deriveHMACKey(addonPassword string) []byte {
	if addonPassword == "" {
		return nil
	}
	sum := sha256.Sum256([]byte(hmacDomainPrefix + addonPassword))
	return sum[:]
}

func signPayload(key []byte, payloadPart string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payloadPart))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func verifyPayloadSignature(key []byte, payloadPart, sigB64 string) bool {
	got, err := base64.RawURLEncoding.Strict().DecodeString(sigB64)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payloadPart))
	want := mac.Sum(nil)
	return hmac.Equal(got, want)
}

func constantTimePasswordMatch(expected, candidate string) bool {
	if expected == "" {
		return true
	}
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(expected)) == 1
}
