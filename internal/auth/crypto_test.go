package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeMachine struct {
	id  MachineID
	err error
}

func (f fakeMachine) Preferred(context.Context) (MachineID, error) { return f.id, f.err }

func (f fakeMachine) Pinned(_ context.Context, source string) (MachineID, error) {
	if f.err != nil {
		return MachineID{}, f.err
	}
	if source != f.id.Source {
		return MachineID{}, errors.New("source unavailable")
	}
	return f.id, nil
}

var testMachine = fakeMachine{id: MachineID{Source: sourceLinuxMachineID, Value: "0123456789abcdef"}}

func TestSealOpenRoundTrip(t *testing.T) {
	sealed, err := seal(rand.Reader, testMachine.id, []byte(`{"secret":"xoxc-1"}`))
	require.NoError(t, err)
	assert.NotContains(t, string(sealed), "xoxc")

	plain, machine, err := open(t.Context(), testMachine, sealed)
	require.NoError(t, err)
	assert.JSONEq(t, `{"secret":"xoxc-1"}`, string(plain))
	assert.Equal(t, testMachine.id, machine)
}

func TestOpenRejectsOtherMachine(t *testing.T) {
	sealed, err := seal(rand.Reader, testMachine.id, []byte("{}"))
	require.NoError(t, err)
	other := fakeMachine{id: MachineID{Source: sourceLinuxMachineID, Value: "ffff"}}
	_, _, err = open(t.Context(), other, sealed)
	require.ErrorIs(t, err, errUndecryptable)
}

func TestOpenRejectsTampering(t *testing.T) {
	sealed, err := seal(rand.Reader, testMachine.id, []byte(`{"a":1}`))
	require.NoError(t, err)
	var env envelope
	require.NoError(t, json.Unmarshal(sealed, &env))

	ct, _ := base64.StdEncoding.DecodeString(env.Ciphertext)
	ct[0] ^= 1
	flipped := env
	flipped.Ciphertext = base64.StdEncoding.EncodeToString(ct)

	sourceSwap := env
	sourceSwap.MachineIDSource = sourceLinuxDBus
	swapMachine := fakeMachine{id: MachineID{Source: sourceLinuxDBus, Value: testMachine.id.Value}}

	for name, tc := range map[string]struct {
		env     envelope
		machine fakeMachine
	}{
		"ciphertext bit": {flipped, testMachine},
		"aad source":     {sourceSwap, swapMachine},
	} {
		t.Run(name, func(t *testing.T) {
			data, _ := json.Marshal(tc.env)
			_, _, err := open(t.Context(), tc.machine, data)
			require.ErrorIs(t, err, errUndecryptable)
		})
	}
}

func TestOpenRejectsMalformedEnvelopes(t *testing.T) {
	good, err := seal(rand.Reader, testMachine.id, []byte("{}"))
	require.NoError(t, err)
	var env map[string]any
	require.NoError(t, json.Unmarshal(good, &env))
	mutate := func(k string, v any) []byte {
		m := map[string]any{}
		for key, val := range env {
			m[key] = val
		}
		if v == nil {
			delete(m, k)
		} else {
			m[k] = v
		}
		b, _ := json.Marshal(m)
		return b
	}
	cases := map[string][]byte{
		"not json":      []byte("nope"),
		"unknown field": mutate("extra", 1),
		"version":       mutate("version", 2),
		"cipher":        mutate("cipher", "chacha"),
		"missing nonce": mutate("nonce", nil),
		"short salt":    mutate("salt", base64.StdEncoding.EncodeToString([]byte("short"))),
		"trailing":      append(append([]byte{}, good...), []byte("{}")...),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, err := open(t.Context(), testMachine, data)
			require.ErrorIs(t, err, errMalformed)
		})
	}
}

func TestVerifier(t *testing.T) {
	v, err := NewConsentVerifier(rand.Reader, " open sesame ")
	require.NoError(t, err)
	require.NoError(t, v.Verify(" open sesame "))
	require.ErrorIs(t, v.Verify("open sesame"), ErrConsentMismatch, "code is exact bytes")
	require.ErrorIs(t, v.Verify(""), ErrConsentMismatch)

	_, err = NewConsentVerifier(rand.Reader, "  \t")
	require.Error(t, err)

	greedy := v
	greedy.Memory = 4 << 20
	require.Error(t, greedy.Verify(" open sesame "))
	assert.NotErrorIs(t, greedy.Verify(" open sesame "), ErrConsentMismatch)
}
