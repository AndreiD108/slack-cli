package auth

import (
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	verifierVersion  = 1
	argonAlgorithm   = "argon2id"
	argonTime        = 3
	argonMemoryKiB   = 64 * 1024
	argonParallelism = 4
	argonHashLen     = 32
	argonSaltLen     = 16
)

// ErrConsentMismatch is a consent code that does not match the verifier.
var ErrConsentMismatch = errors.New("consent code does not match")

// ConsentVerifier is the stored Argon2id hash of a login's consent code.
type ConsentVerifier struct {
	Version     int    `json:"version"`
	Algorithm   string `json:"algorithm"`
	Time        uint32 `json:"time"`
	Memory      uint32 `json:"memory"`
	Parallelism uint8  `json:"parallelism"`
	Salt        string `json:"salt"`
	Hash        string `json:"hash"`
}

// NewConsentVerifier hashes code. The code is used byte for byte; only an
// all-whitespace code is rejected.
func NewConsentVerifier(random io.Reader, code string) (ConsentVerifier, error) {
	if strings.TrimSpace(code) == "" {
		return ConsentVerifier{}, errors.New("consent code is empty")
	}
	salt := make([]byte, argonSaltLen)
	if _, err := io.ReadFull(random, salt); err != nil {
		return ConsentVerifier{}, fmt.Errorf("auth: consent salt: %w", err)
	}
	hash := argon2.IDKey([]byte(code), salt, argonTime, argonMemoryKiB, argonParallelism, argonHashLen)
	return ConsentVerifier{
		Version:     verifierVersion,
		Algorithm:   argonAlgorithm,
		Time:        argonTime,
		Memory:      argonMemoryKiB,
		Parallelism: argonParallelism,
		Salt:        base64.StdEncoding.EncodeToString(salt),
		Hash:        base64.StdEncoding.EncodeToString(hash),
	}, nil
}

// Verify returns nil when code matches, ErrConsentMismatch when it does not,
// and another error when the verifier itself is unusable.
func (v ConsentVerifier) Verify(code string) error {
	salt, want, err := v.decode()
	if err != nil {
		return err
	}
	got := argon2.IDKey([]byte(code), salt, v.Time, v.Memory, v.Parallelism, uint32(len(want)))
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return ErrConsentMismatch
	}
	return nil
}

// decode accepts only the pinned parameters, so a tampered verifier cannot
// demand unbounded memory or time.
func (v ConsentVerifier) decode() (salt, hash []byte, err error) {
	if v.Version != verifierVersion || v.Algorithm != argonAlgorithm || v.Time != argonTime ||
		v.Memory != argonMemoryKiB || v.Parallelism != argonParallelism {
		return nil, nil, errors.New("auth: unsupported consent verifier parameters")
	}
	salt, err = decodeExact(v.Salt, argonSaltLen)
	if err != nil {
		return nil, nil, fmt.Errorf("auth: consent verifier salt: %w", err)
	}
	hash, err = decodeExact(v.Hash, argonHashLen)
	if err != nil {
		return nil, nil, fmt.Errorf("auth: consent verifier hash: %w", err)
	}
	return salt, hash, nil
}
