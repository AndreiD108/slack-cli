package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
)

const secretPurpose = "slack-cli/webhook-bearer/v1"

// SealSecret encrypts a webhook bearer, binding it to its archive identity and inbox.
func SealSecret(ctx context.Context, binding string, plain []byte) ([]byte, error) {
	machine, err := (SystemMachine{}).Preferred(ctx)
	if err != nil {
		return nil, err
	}
	salt, nonce := make([]byte, saltSize), make([]byte, nonceSize)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	gcm, err := purposeGCM(machine, salt, secretPurpose)
	if err != nil {
		return nil, err
	}
	return json.Marshal(envelope{
		Version: envelopeVersion, KDF: kdfName, Cipher: cipherName, MachineIDSource: machine.Source,
		Salt: base64.StdEncoding.EncodeToString(salt), Nonce: base64.StdEncoding.EncodeToString(nonce),
		Ciphertext: base64.StdEncoding.EncodeToString(gcm.Seal(nil, nonce, plain, []byte(secretPurpose+"\x00"+machine.Source+"\x00"+binding))),
	})
}

// OpenSecret opens only a bearer sealed for this machine and binding.
func OpenSecret(ctx context.Context, binding string, data []byte) ([]byte, error) {
	env, err := decodeEnvelope(data)
	if err != nil {
		return nil, errors.New("cannot decrypt webhook authentication")
	}
	machine, err := (SystemMachine{}).Pinned(ctx, env.MachineIDSource)
	if err != nil {
		return nil, errors.New("cannot decrypt webhook authentication")
	}
	salt, e1 := decodeExact(env.Salt, saltSize)
	nonce, e2 := decodeExact(env.Nonce, nonceSize)
	ciphertext, e3 := base64.StdEncoding.DecodeString(env.Ciphertext)
	if errors.Join(e1, e2, e3) != nil {
		return nil, errors.New("cannot decrypt webhook authentication")
	}
	gcm, err := purposeGCM(machine, salt, secretPurpose)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, nonce, ciphertext, []byte(secretPurpose+"\x00"+machine.Source+"\x00"+binding))
	if err != nil {
		return nil, errors.New("cannot decrypt webhook authentication")
	}
	return plain, nil
}
