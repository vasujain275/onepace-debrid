package security

import "errors"

var (
	ErrInvalidSecret    = errors.New("invalid config secret")
	ErrInvalidToken     = errors.New("invalid config token")
	ErrInvalidSignature = errors.New("invalid token signature")
	ErrInvalidConfig    = errors.New("invalid user config")
	ErrDecryptionFailed = errors.New("config token decryption failed")
)
