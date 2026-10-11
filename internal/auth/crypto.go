package auth

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

const (
	envelopeVersion = 1
	kdfName         = "hkdf-sha256"
	cipherName      = "aes-256-gcm"
	keySize         = 32
	saltSize        = 32
	nonceSize       = 12
	hkdfInfo        = "slack-cli/registry/v1"
	// applicationKeyHex makes a copied registry useless without this binary;
	// it resists scanners, not an attacker who controls the machine.
	applicationKeyHex = "54c51f200fb9542a210c70b8e91b176a953f3c9d26daee79b71249abd4154280"
)

var (
	errUndecryptable = errors.New("registry cannot be decrypted on this machine")
	errMalformed     = errors.New("registry file is malformed")
)

// envelope is the registry file: the sealed registry JSON and how to open it.
type envelope struct {
	Version         int    `json:"version"`
	KDF             string `json:"kdf"`
	Cipher          string `json:"cipher"`
	MachineIDSource string `json:"machine_id_source"`
	Salt            string `json:"salt"`
	Nonce           string `json:"nonce"`
	Ciphertext      string `json:"ciphertext"`
}

func seal(random io.Reader, machine MachineID, payload []byte) ([]byte, error) {
	if machine.Source == "" || machine.Value == "" {
		return nil, errors.New("auth: empty machine identity")
	}
	salt := make([]byte, saltSize)
	nonce := make([]byte, nonceSize)
	if _, err := io.ReadFull(random, salt); err != nil {
		return nil, fmt.Errorf("auth: salt: %w", err)
	}
	if _, err := io.ReadFull(random, nonce); err != nil {
		return nil, fmt.Errorf("auth: nonce: %w", err)
	}
	gcm, err := newGCM(machine, salt)
	if err != nil {
		return nil, err
	}
	env := envelope{
		Version:         envelopeVersion,
		KDF:             kdfName,
		Cipher:          cipherName,
		MachineIDSource: machine.Source,
		Salt:            base64.StdEncoding.EncodeToString(salt),
		Nonce:           base64.StdEncoding.EncodeToString(nonce),
		Ciphertext:      base64.StdEncoding.EncodeToString(gcm.Seal(nil, nonce, payload, aad(machine.Source))),
	}
	out, err := json.Marshal(env)
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// open decrypts an envelope with the identity source it records and returns
// the payload and that identity, which later seals reuse.
func open(ctx context.Context, machines MachineResolver, data []byte) ([]byte, MachineID, error) {
	env, err := decodeEnvelope(data)
	if err != nil {
		return nil, MachineID{}, err
	}
	machine, err := machines.Pinned(ctx, env.MachineIDSource)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, MachineID{}, ctxErr
		}
		return nil, MachineID{}, fmt.Errorf("%w: machine identity %s: %w", errUndecryptable, env.MachineIDSource, err)
	}
	salt, err1 := decodeExact(env.Salt, saltSize)
	nonce, err2 := decodeExact(env.Nonce, nonceSize)
	ciphertext, err3 := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err := errors.Join(err1, err2, err3); err != nil {
		return nil, MachineID{}, fmt.Errorf("%w: %w", errMalformed, err)
	}
	gcm, err := newGCM(machine, salt)
	if err != nil {
		return nil, MachineID{}, err
	}
	plain, err := gcm.Open(nil, nonce, ciphertext, aad(env.MachineIDSource))
	if err != nil {
		return nil, MachineID{}, errUndecryptable
	}
	return plain, machine, nil
}

func decodeEnvelope(data []byte) (envelope, error) {
	var env envelope
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&env); err != nil {
		return envelope{}, fmt.Errorf("%w: %w", errMalformed, err)
	}
	if dec.More() {
		return envelope{}, fmt.Errorf("%w: trailing data", errMalformed)
	}
	if env.Version != envelopeVersion || env.KDF != kdfName || env.Cipher != cipherName {
		return envelope{}, fmt.Errorf("%w: unsupported envelope version %d (%s, %s)", errMalformed, env.Version, env.KDF, env.Cipher)
	}
	if env.MachineIDSource == "" || env.Salt == "" || env.Nonce == "" || env.Ciphertext == "" {
		return envelope{}, fmt.Errorf("%w: incomplete envelope", errMalformed)
	}
	return env, nil
}

func decodeExact(s string, size int) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, err
	}
	if len(b) != size {
		return nil, fmt.Errorf("want %d bytes, got %d", size, len(b))
	}
	return b, nil
}

func newGCM(machine MachineID, salt []byte) (cipher.AEAD, error) {
	return purposeGCM(machine, salt, hkdfInfo)
}

func purposeGCM(machine MachineID, salt []byte, purpose string) (cipher.AEAD, error) {
	appKey, err := hex.DecodeString(applicationKeyHex)
	if err != nil {
		return nil, err
	}
	secret := append(appKey, []byte("\x00"+machine.Source+"\x00"+machine.Value)...)
	key, err := hkdf.Key(sha256.New, secret, salt, purpose, keySize)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func aad(machineSource string) []byte {
	return []byte("slack-cli\x00registry\x00" + machineSource)
}
