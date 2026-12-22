package linkedingo

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Exercise field-level formats with an ephemeral test key, including pages
// that still advertise the legacy key at the same time.
func TestLoginPasswordFieldEncryption(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	pub := base64.StdEncoding.EncodeToString(der)
	legacy := &loginEncryption{PublicKey: pub, Salt: base64.StdEncoding.EncodeToString([]byte("testonly"))}
	const password = " test + # > 😀 "
	for _, scheme := range []string{passwordEncryptionSchemeV1, passwordEncryptionSchemeV2} {
		t.Run(scheme, func(t *testing.T) {
			nonce := make([]byte, 12)
			_, _ = rand.Read(nonce)
			expr := func(field string, v any) map[string]any {
				return map[string]any{"expression": map[string]any{field: v}}
			}
			row := map[string]any{
				"valueStateKey": map[string]any{"key": map[string]any{"value": map[string]any{"$case": "id", "id": "password-state"}}},
				"passwordEncryptionData": map[string]any{
					"encryptionScheme":       scheme,
					"publicKey":              expr("stringValue", pub),
					"nonce":                  expr("stringValue", base64.StdEncoding.EncodeToString(nonce)),
					"nonceCreationTimestamp": expr("signedLongValue", "$n1700000000001"),
				},
			}
			fixture := passwordBootstrapFixture(t, legacy)
			prefix, data, ok := strings.Cut(fixture, " = ")
			require.True(t, ok)
			var chunks []string
			require.NoError(t, json.NewDecoder(strings.NewReader(data)).Decode(&chunks))
			chunks = append(chunks, "3:"+string(mustJSON(t, row))+"\n")
			page, err := parsePasswordLoginPage([]byte(prefix + " = " + string(mustJSON(t, chunks)) + ";</script>"))
			require.NoError(t, err)
			require.NotNil(t, page.Encryption)
			require.Contains(t, page.PasswordEncryptions, "password-state")
			page.Payload["passwordEncryptionScheme"] = strings.ToUpper(scheme)
			body, err := page.request("synthetic@example.invalid", password)
			require.NoError(t, err)
			require.NotContains(t, string(body), "test + #")
			var wire struct {
				States             []struct{ Key, Value string }
				RequestedArguments struct{ States []struct{ Key, Value string } }
			}
			require.NoError(t, json.Unmarshal(body, &wire))
			require.Equal(t, wire.States, wire.RequestedArguments.States)
			require.Len(t, wire.States, 4)
			require.Equal(t, "password-state", wire.States[3].Key)
			decoder := base64.StdEncoding
			if scheme == passwordEncryptionSchemeV1 {
				decoder = base64.RawURLEncoding
			}
			token, err := decoder.DecodeString(wire.States[3].Value)
			require.NoError(t, err)
			require.Greater(t, len(token), key.Size())
			secret, err := rsa.DecryptOAEP(sha256.New(), rand.Reader, key, token[:key.Size()], nil)
			require.NoError(t, err)
			defer clear(secret)
			block, err := aes.NewCipher(secret)
			require.NoError(t, err)
			gcm, err := cipher.NewGCM(block)
			require.NoError(t, err)
			plain, err := gcm.Open(nil, nonce, token[key.Size():], nil)
			require.NoError(t, err)
			if scheme == passwordEncryptionSchemeV2 {
				require.GreaterOrEqual(t, len(plain), 8)
				require.Equal(t, uint64(1700000000001), binary.BigEndian.Uint64(plain[:8]))
				plain = plain[8:]
			}
			require.Equal(t, password, string(plain))

			// A different field's metadata cannot authorize a legacy fallback.
			delete(page.PasswordEncryptions, "password-state")
			_, err = page.request("synthetic@example.invalid", password)
			require.ErrorIs(t, err, errUnsupportedLoginEncryption)
		})
	}
}

func TestLoginPasswordFieldInvalidConfig(t *testing.T) {
	for _, tc := range []passwordEncryption{
		{Scheme: "untrusted-sentinel"},
		{Scheme: passwordEncryptionSchemeV2},
		{Scheme: passwordEncryptionSchemeV2, HasTimestamp: true, PublicKey: "malformed"},
	} {
		_, err := tc.encrypt("dummy")
		require.ErrorIs(t, err, errUnsupportedLoginEncryption)
		require.NotContains(t, err.Error(), "untrusted-sentinel")
	}
}
