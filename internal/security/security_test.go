package security

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func mustRandomSecret(t *testing.T) []byte {
	t.Helper()
	b := make([]byte, secretKeySize)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	return b
}

func TestParseSecret(t *testing.T) {
	validRaw := mustRandomSecret(t)
	validB64 := base64.StdEncoding.EncodeToString(validRaw)
	shortB64 := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xab}, 16))
	longB64 := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xcd}, 33))
	badB64 := "not-valid-base64!@#$"

	tests := []struct {
		name    string
		input   string
		wantNil bool
		want    []byte
		wantErr error
	}{
		{name: "empty", input: "", wantNil: true},
		{name: "whitespace only", input: "   \t\n  ", wantNil: true},
		{name: "valid 32-byte", input: validB64, want: validRaw},
		{name: "valid with surrounding whitespace", input: "  " + validB64 + "\n", want: validRaw},
		{name: "wrong length short", input: shortB64, wantErr: ErrInvalidSecret},
		{name: "wrong length long", input: longB64, wantErr: ErrInvalidSecret},
		{name: "bad base64", input: badB64, wantErr: ErrInvalidSecret},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseSecret(tc.input)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("got err %v, want %v", err, tc.wantErr)
				}
				if tc.input != "" && strings.Contains(err.Error(), strings.TrimSpace(tc.input)) {
					t.Fatalf("error leaked secret input: %q", err.Error())
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if tc.wantNil && got != nil {
				t.Fatalf("expected nil, got %d bytes", len(got))
			}
			if !bytes.Equal(got, tc.want) {
				t.Fatalf("got %x, want %x", got, tc.want)
			}
		})
	}
}

func TestNewConfigCodec_SecretValidationAndDefensiveCopy(t *testing.T) {
	tests := []struct {
		name    string
		length  int
		wantErr error
	}{
		{name: "empty plaintext", length: 0},
		{name: "16 bytes rejected", length: 16, wantErr: ErrInvalidSecret},
		{name: "31 bytes rejected", length: 31, wantErr: ErrInvalidSecret},
		{name: "32 bytes accepted", length: 32},
		{name: "33 bytes rejected", length: 33, wantErr: ErrInvalidSecret},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var secret []byte
			if tc.length > 0 {
				secret = bytes.Repeat([]byte{0x42}, tc.length)
			}
			codec, err := NewConfigCodec(secret, "")
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("got err %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if got := codec.Encrypted(); got != (tc.length == 32) {
				t.Fatalf("Encrypted() = %v, want %v", got, tc.length == 32)
			}
		})
	}

	t.Run("defensive copy isolates caller mutation", func(t *testing.T) {
		secret := mustRandomSecret(t)
		original := append([]byte(nil), secret...)
		codec, err := NewConfigCodec(secret, "")
		if err != nil {
			t.Fatalf("NewConfigCodec: %v", err)
		}
		cfg := DefaultUserConfig()
		cfg.TorBoxKey = "tb_secret_copy_test"
		token, err := codec.Encode(cfg)
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		// Mutate caller slice after codec creation.
		for i := range secret {
			secret[i] ^= 0xff
		}

		// Codec must still use the original key, matching a fresh codec built from original.
		got, err := codec.Decode(token)
		if err != nil {
			t.Fatalf("Decode after caller mutation: %v", err)
		}
		if got != cfg {
			t.Fatalf("got %+v, want %+v", got, cfg)
		}
		fresh, err := NewConfigCodec(original, "")
		if err != nil {
			t.Fatalf("NewConfigCodec(original): %v", err)
		}
		if _, err := fresh.Decode(token); err != nil {
			t.Fatalf("fresh codec failed to decode token: %v", err)
		}
	})
}

func TestConfigCodec_RoundTripAndWireFormat(t *testing.T) {
	secret := mustRandomSecret(t)
	rawKey := "tb_super_secret_torbox_key_123456"
	password := "grand-line-password"

	tests := []struct {
		name       string
		secret     []byte
		password   string
		wantPrefix string
		wantParts  int
		wantEnc    bool
		wantPwReq  bool
	}{
		{
			name:       "plain unsigned",
			wantPrefix: "v1p",
			wantParts:  2,
			wantEnc:    false,
			wantPwReq:  false,
		},
		{
			name:       "encrypted unsigned",
			secret:     secret,
			wantPrefix: "v1e",
			wantParts:  2,
			wantEnc:    true,
			wantPwReq:  false,
		},
		{
			name:       "plain signed",
			password:   password,
			wantPrefix: "v1p",
			wantParts:  3,
			wantEnc:    false,
			wantPwReq:  true,
		},
		{
			name:       "encrypted signed",
			secret:     secret,
			password:   password,
			wantPrefix: "v1e",
			wantParts:  3,
			wantEnc:    true,
			wantPwReq:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			codec, err := NewConfigCodec(tc.secret, tc.password)
			if err != nil {
				t.Fatalf("NewConfigCodec: %v", err)
			}
			if codec.Encrypted() != tc.wantEnc {
				t.Fatalf("Encrypted() = %v, want %v", codec.Encrypted(), tc.wantEnc)
			}
			if codec.PasswordRequired() != tc.wantPwReq {
				t.Fatalf("PasswordRequired() = %v, want %v", codec.PasswordRequired(), tc.wantPwReq)
			}

			cfg := UserConfig{
				Version:       1,
				TorBoxKey:     rawKey,
				AllowUncached: false,
				P2PFallback:   false,
				Seed:          SeedNo,
			}

			tok1, err := codec.Encode(cfg)
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			parts := strings.Split(tok1, ".")
			if len(parts) != tc.wantParts {
				t.Fatalf("token parts = %d, want %d", len(parts), tc.wantParts)
			}
			if parts[0] != tc.wantPrefix {
				t.Fatalf("prefix = %q, want %q", parts[0], tc.wantPrefix)
			}

			if tc.wantEnc {
				tok2, err := codec.Encode(cfg)
				if err != nil {
					t.Fatalf("second Encode: %v", err)
				}
				if tok1 == tok2 {
					t.Fatalf("expected non-deterministic nonce across encrypted encodes")
				}
				for _, forbidden := range []string{
					rawKey,
					base64.RawURLEncoding.EncodeToString([]byte(rawKey)),
					base64.StdEncoding.EncodeToString([]byte(rawKey)),
				} {
					if strings.Contains(tok1, forbidden) {
						t.Fatalf("encrypted token leaked key material")
					}
				}
			}

			if tc.wantPwReq && strings.Contains(tok1, password) {
				t.Fatalf("signed token leaked raw password")
			}

			got, err := codec.Decode(tok1)
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if got != cfg {
				t.Fatalf("got %+v, want %+v", got, cfg)
			}
		})
	}
}

func TestConfigCodec_DecodeSecurityFailures(t *testing.T) {
	secretA := mustRandomSecret(t)
	secretB := mustRandomSecret(t)
	passwordA := "pw-alpha-secret"
	passwordB := "pw-bravo-secret"
	rawKey := "tb_sensitive_api_key_987654"

	plainCodec, _ := NewConfigCodec(nil, "")
	encCodecA, _ := NewConfigCodec(secretA, "")
	encCodecB, _ := NewConfigCodec(secretB, "")
	plainSignedA, _ := NewConfigCodec(nil, passwordA)
	plainSignedB, _ := NewConfigCodec(nil, passwordB)
	encSignedA, _ := NewConfigCodec(secretA, passwordA)
	encSignedB, _ := NewConfigCodec(secretB, passwordB)

	cfg := DefaultUserConfig()
	cfg.TorBoxKey = rawKey

	plainTok, err := plainCodec.Encode(cfg)
	if err != nil {
		t.Fatalf("plain Encode: %v", err)
	}
	encTokA, err := encCodecA.Encode(cfg)
	if err != nil {
		t.Fatalf("enc Encode: %v", err)
	}
	encSignedTokA, err := encSignedA.Encode(cfg)
	if err != nil {
		t.Fatalf("encSigned Encode: %v", err)
	}
	plainSignedTokA, err := plainSignedA.Encode(cfg)
	if err != nil {
		t.Fatalf("plainSigned Encode: %v", err)
	}

	// Build bit-flipped encrypted token.
	encParts := strings.Split(encTokA, ".")
	rawCipher, err := base64.RawURLEncoding.DecodeString(encParts[1])
	if err != nil {
		t.Fatalf("decode enc body: %v", err)
	}
	flipped := append([]byte(nil), rawCipher...)
	flipped[len(flipped)-1] ^= 0x01
	bitFlippedTok := "v1e." + base64.RawURLEncoding.EncodeToString(flipped)

	// Truncated nonce/body tokens.
	truncNonceTok := "v1e." + base64.RawURLEncoding.EncodeToString(rawCipher[:8])
	truncTagTok := "v1e." + base64.RawURLEncoding.EncodeToString(rawCipher[:gcmNonceSize+4])

	// Tampered payload on signed token (signature preserved).
	sigParts := strings.Split(encSignedTokA, ".")
	tamperedSignedTok := "v1e." + encParts[1] + "." + sigParts[2]

	// Non-canonical trailing padding bit flipped in 43-char HMAC signature.
	const b64URLAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	lastIdx := strings.IndexByte(b64URLAlphabet, sigParts[2][len(sigParts[2])-1])
	nonCanonSig := sigParts[2][:len(sigParts[2])-1] + string(b64URLAlphabet[lastIdx^0x01])
	nonCanonSigTok := sigParts[0] + "." + sigParts[1] + "." + nonCanonSig

	// Invalid JSON payload.
	badJSONTok := "v1p." + base64.RawURLEncoding.EncodeToString([]byte(`{not-json`))

	// Invalid schema fields.
	badVerTok := "v1p." + base64.RawURLEncoding.EncodeToString([]byte(`{"v":2,"u":true,"p2p":true,"s":1}`))
	badSeed0Tok := "v1p." + base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"u":true,"p2p":true,"s":0}`))
	badSeed4Tok := "v1p." + base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"u":true,"p2p":true,"s":4}`))

	tests := []struct {
		name    string
		codec   *ConfigCodec
		token   string
		wantErr error
	}{
		{name: "wrong secret", codec: encCodecB, token: encTokA, wantErr: ErrDecryptionFailed},
		{name: "bit-flipped ciphertext", codec: encCodecA, token: bitFlippedTok, wantErr: ErrDecryptionFailed},
		{name: "truncated nonce", codec: encCodecA, token: truncNonceTok, wantErr: ErrDecryptionFailed},
		{name: "truncated tag", codec: encCodecA, token: truncTagTok, wantErr: ErrDecryptionFailed},
		{name: "downgrade v1p to encrypted codec", codec: encCodecA, token: plainTok, wantErr: ErrInvalidToken},
		{name: "v1e sent to plain codec", codec: plainCodec, token: encTokA, wantErr: ErrDecryptionFailed},
		{name: "unknown prefix", codec: plainCodec, token: "v2p.abc", wantErr: ErrInvalidToken},
		{name: "unexpected 3 parts when password unset", codec: plainCodec, token: plainSignedTokA, wantErr: ErrInvalidToken},
		{name: "missing signature when password set", codec: encSignedA, token: encTokA, wantErr: ErrInvalidSignature},
		{name: "extra dot part when password set", codec: encSignedA, token: encSignedTokA + ".extra", wantErr: ErrInvalidSignature},
		{name: "wrong password signature on encrypted token", codec: encSignedB, token: encSignedTokA, wantErr: ErrInvalidSignature},
		{name: "wrong password signature on plain token", codec: plainSignedB, token: plainSignedTokA, wantErr: ErrInvalidSignature},
		{name: "tampered payload on signed token", codec: encSignedA, token: tamperedSignedTok, wantErr: ErrInvalidSignature},
		{name: "non-canonical trailing signature bits", codec: encSignedA, token: nonCanonSigTok, wantErr: ErrInvalidSignature},
		{name: "signed downgrade v1p to encrypted signed codec", codec: encSignedA, token: plainSignedTokA, wantErr: ErrInvalidToken},
		{name: "invalid base64 body", codec: plainCodec, token: "v1p.!!!invalid!!!", wantErr: ErrInvalidToken},
		{name: "invalid json", codec: plainCodec, token: badJSONTok, wantErr: ErrInvalidConfig},
		{name: "version mismatch", codec: plainCodec, token: badVerTok, wantErr: ErrInvalidConfig},
		{name: "seed 0", codec: plainCodec, token: badSeed0Tok, wantErr: ErrInvalidConfig},
		{name: "seed 4", codec: plainCodec, token: badSeed4Tok, wantErr: ErrInvalidConfig},
		{name: "empty token", codec: plainCodec, token: "", wantErr: ErrInvalidToken},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.codec.Decode(tc.token)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
			msg := err.Error()
			for _, secret := range []string{rawKey, passwordA, passwordB, tc.token} {
				if secret != "" && strings.Contains(msg, secret) {
					t.Fatalf("error %q leaked sensitive value", msg)
				}
			}
		})
	}
}

func TestVerifyPassword(t *testing.T) {
	unsetCodec, _ := NewConfigCodec(nil, "")
	setCodec, _ := NewConfigCodec(nil, "correct-horse-battery-staple")

	tests := []struct {
		name      string
		codec     *ConfigCodec
		candidate string
		want      bool
	}{
		{name: "unset allows empty", codec: unsetCodec, candidate: "", want: true},
		{name: "unset allows any", codec: unsetCodec, candidate: "anything", want: true},
		{name: "set matches", codec: setCodec, candidate: "correct-horse-battery-staple", want: true},
		{name: "set mismatch", codec: setCodec, candidate: "wrong-password", want: false},
		{name: "set rejects empty", codec: setCodec, candidate: "", want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.codec.VerifyPassword(tc.candidate); got != tc.want {
				t.Fatalf("VerifyPassword() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestUserConfig_ValidateAndEncodeDefaults(t *testing.T) {
	tests := []struct {
		name    string
		in      UserConfig
		want    UserConfig
		wantErr error
	}{
		{
			name: "default config valid",
			in:   DefaultUserConfig(),
			want: UserConfig{Version: 1, AllowUncached: true, P2PFallback: true, Seed: SeedAuto},
		},
		{
			name: "keyless forces p2p fallback",
			in:   UserConfig{Version: 1, TorBoxKey: "   ", AllowUncached: false, P2PFallback: false, Seed: SeedYes},
			want: UserConfig{Version: 1, TorBoxKey: "", AllowUncached: false, P2PFallback: true, Seed: SeedYes},
		},
		{
			name: "trims key whitespace",
			in:   UserConfig{Version: 1, TorBoxKey: "  tb_trimmed_key  ", AllowUncached: true, P2PFallback: false, Seed: SeedNo},
			want: UserConfig{Version: 1, TorBoxKey: "tb_trimmed_key", AllowUncached: true, P2PFallback: false, Seed: SeedNo},
		},
		{
			name:    "version mismatch",
			in:      UserConfig{Version: 2, Seed: SeedAuto},
			wantErr: ErrInvalidConfig,
		},
		{
			name:    "seed 0 rejected",
			in:      UserConfig{Version: 1, Seed: 0},
			wantErr: ErrInvalidConfig,
		},
		{
			name:    "seed 4 rejected",
			in:      UserConfig{Version: 1, Seed: 4},
			wantErr: ErrInvalidConfig,
		},
		{
			name:    "oversized key rejected",
			in:      UserConfig{Version: 1, TorBoxKey: strings.Repeat("a", 257), Seed: SeedAuto},
			wantErr: ErrInvalidConfig,
		},
		{
			name: "max length 256 accepted",
			in:   UserConfig{Version: 1, TorBoxKey: strings.Repeat("a", 256), Seed: SeedAuto},
			want: UserConfig{Version: 1, TorBoxKey: strings.Repeat("a", 256), Seed: SeedAuto},
		},
	}

	codec, _ := NewConfigCodec(nil, "")
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := tc.in
			err := cfg.Validate()
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Validate() err = %v, want %v", err, tc.wantErr)
				}
				if tc.in.TorBoxKey != "" && strings.Contains(err.Error(), tc.in.TorBoxKey) {
					t.Fatalf("error leaked TorBoxKey")
				}
				if _, encErr := codec.Encode(tc.in); !errors.Is(encErr, tc.wantErr) {
					t.Fatalf("Encode() err = %v, want %v", encErr, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if cfg != tc.want {
				t.Fatalf("got %+v, want %+v", cfg, tc.want)
			}
		})
	}
}

func TestDecodeForEdit(t *testing.T) {
	codec, err := NewConfigCodec(mustRandomSecret(t), "secret-pw")
	if err != nil {
		t.Fatalf("NewConfigCodec: %v", err)
	}

	tests := []struct {
		name     string
		key      string
		wantHas  bool
		wantMask string
	}{
		{name: "keyless", key: "", wantHas: false, wantMask: ""},
		{name: "short key len 4", key: "abcd", wantHas: true, wantMask: "••••"},
		{name: "regular key", key: "mysecretkey9876", wantHas: true, wantMask: "••••9876"},
		{name: "tb prefixed key", key: "tb_live_12345678wxyz", wantHas: true, wantMask: "tb_••••wxyz"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := UserConfig{
				Version:       1,
				TorBoxKey:     tc.key,
				AllowUncached: false,
				P2PFallback:   true,
				Seed:          SeedYes,
			}
			tok, err := codec.Encode(cfg)
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			edit, err := codec.DecodeForEdit(tok)
			if err != nil {
				t.Fatalf("DecodeForEdit: %v", err)
			}
			if edit.Version != 1 || edit.AllowUncached != false || edit.P2PFallback != true || edit.Seed != SeedYes {
				t.Fatalf("unexpected editable fields: %+v", edit)
			}
			if edit.HasTorBoxKey != tc.wantHas {
				t.Fatalf("HasTorBoxKey = %v, want %v", edit.HasTorBoxKey, tc.wantHas)
			}
			if edit.MaskedKey != tc.wantMask {
				t.Fatalf("MaskedKey = %q, want %q", edit.MaskedKey, tc.wantMask)
			}
			if tc.key != "" && strings.Contains(edit.MaskedKey, tc.key) {
				t.Fatalf("MaskedKey leaked full key: %q", edit.MaskedKey)
			}
		})
	}
}
