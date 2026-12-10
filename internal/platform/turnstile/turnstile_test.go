package turnstile_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/platform/turnstile"
)

func TestEnabledOnlyWithASecret(t *testing.T) {
	t.Parallel()

	assert.False(t, turnstile.New("", "").Enabled(), "no secret: the captcha is off")
	assert.True(t, turnstile.New("secret", "").Enabled())

	var none *turnstile.Verifier

	assert.False(t, none.Enabled())
}

func TestVerify(t *testing.T) {
	t.Parallel()

	var form map[string][]string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()

		form = r.PostForm

		switch r.PostForm.Get("response") {
		case "good":
			_, _ = w.Write([]byte(`{"success": true}`))
		case "bad":
			_, _ = w.Write([]byte(`{"success": false, "error-codes": ["invalid-input-response"]}`))
		case "broken":
			_, _ = w.Write([]byte(`not json`))
		default:
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	t.Cleanup(server.Close)

	v := turnstile.New("the-secret", server.URL)

	ok, err := v.Verify(t.Context(), "good", "203.0.113.7")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, []string{"the-secret"}, form["secret"])
	assert.Equal(t, []string{"good"}, form["response"])
	assert.Equal(t, []string{"203.0.113.7"}, form["remoteip"])

	ok, err = v.Verify(t.Context(), "bad", "")
	require.NoError(t, err)
	assert.False(t, ok)
	assert.NotContains(t, form, "remoteip", "no address is sent when none is known")

	_, err = v.Verify(t.Context(), "broken", "")
	require.Error(t, err)

	_, err = v.Verify(t.Context(), "other", "")
	require.Error(t, err, "an error status is no answer")

	_, err = turnstile.New("s", "http://127.0.0.1:1").Verify(t.Context(), "x", "")
	require.Error(t, err, "an unreachable service is no answer")

	_, err = turnstile.New("s", "://bad").Verify(t.Context(), "x", "")
	require.Error(t, err)
}
