package linkedingo

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// A Flight action may reference a later length-delimited text row. Use
// synthetic protobuf fields so no captured login data enters the fixtures.
func TestLoginCompactActionReference(t *testing.T) {
	field := func(number int, payload []byte) []byte {
		tag := binary.AppendUvarint(nil, uint64(number<<3|2))
		tag = binary.AppendUvarint(tag, uint64(len(payload)))
		return append(tag, payload...)
	}
	state := field(2, []byte("MemoryNamespace"))
	state = append(state, field(3, field(1, []byte("password-state")))...)
	state = append(state, 4<<3, 1)
	server := field(1, []byte(passwordAuthenticationRequest))
	server = append(server, field(6, field(2, state))...)
	anyAction := binary.AppendUvarint([]byte{1 << 3}, uint64(compactActionServerRequest)<<1)
	anyAction = append(anyAction, field(2, server)...)
	encoded := base64.StdEncoding.EncodeToString(anyAction)
	for _, tc := range []struct{ name, reference, extra string }{
		{"inline", encoded, ""},
		{"text", "$2", fmt.Sprintf("2:T%x,%s\n", len(encoded), encoded)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := fmt.Sprintf("0:{\"actions\":[{\"$c\":%q}]}\n%s", tc.reference, tc.extra)
			var action map[string]any
			visitFlightRows([]byte(response), func(id string, v any) {
				if id == "0" {
					action = findServerRequest(v, passwordAuthenticationRequest, 0)
				}
			})
			require.NotNil(t, action)
			keys, ok := object(action["requestedArguments"])["requestedStateKeys"].([]any)
			require.True(t, ok)
			require.Len(t, keys, 1)
			require.Equal(t, true, object(keys[0])["isEncrypted"])
			require.Equal(t, "password-state", object(object(object(keys[0])["key"])["value"])["id"])
		})
	}
}

func TestCompactLoginMalformedDataIsNotAnAction(t *testing.T) {
	for _, body := range []string{
		`0:{"actions":[{"$c":"$missing"}]}`,
		`0:{"actions":[{"$c":"bad!"}]}`,
		"0:{\"actions\":[{\"$c\":\"$2\"}]}\n2:Tff,AQ==\n",
	} {
		visitFlightRows([]byte(body), func(_ string, v any) {
			require.Nil(t, findServerRequest(v, passwordAuthenticationRequest, 0))
		})
	}
}
