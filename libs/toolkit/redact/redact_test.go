package redact

import (
	"encoding/base64"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsSensitiveKey(t *testing.T) {
	t.Parallel()

	tests := []struct {
		key  string
		want bool
	}{
		// Case, separators and common credential vocabulary.
		{"password", true},
		{"basicAuthPassword", true},
		{"client_secret", true},
		{"secretAccessKey", true},
		{"accessToken", true},
		{"refresh-token", true},
		{"privateKey", true},
		{"apiKey", true},
		{"API_KEY", true},
		{"api-key", true},
		{"X-Api-Key", true},
		{"accessKeyId", true},
		{"sigV4AccessKey", true},
		{"customHttpHeaders", true},
		{"httpHeaderValue1", true},
		{"credential", true},
		{"authorization", true},
		{"bearer", true},
		{"auth", true},
		{"pass", true},
		{"pwd", true},
		{"fs.s3a.access.key", true},
		{"spark.hadoop.fs.s3a.secret.key", true},
		// Benign keys must survive.
		{"authMode", false},
		{"oauthPassThru", false},
		{"timeField", false},
		{"database", false},
		{"region", false},
		{"maxLines", false},
		{"tokenizer", true}, // "token" fragment: over-redaction is intentional
		{"", false},
	}

	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, IsSensitiveKey(tt.key))
		})
	}
}

func TestJSONRedactsNestedSecrets(t *testing.T) {
	t.Parallel()

	var in any
	require.NoError(t, json.Unmarshal([]byte(`{
		"jsonData": {
			"sigV4": {"accessKey": "AKIA-SECRET", "secretKey": "SHHH"},
			"timeField": "@timestamp",
			"authMode": "oidc"
		},
		"items": [{"apiKey": "a"}, {"accessKey": "b"}, {"name": "n"}],
		"apiKey": 12345,
		"accessKey": true,
		"token": null,
		"plain": "kept"
	}`), &in))

	got := JSON(in)
	gotJSON, err := json.Marshal(got)
	require.NoError(t, err)

	assert.JSONEq(t, `{
		"jsonData": {
			"sigV4": {"accessKey": "<redacted>", "secretKey": "<redacted>"},
			"timeField": "@timestamp",
			"authMode": "oidc"
		},
		"items": [{"apiKey": "<redacted>"}, {"accessKey": "<redacted>"}, {"name": "n"}],
		"apiKey": "<redacted>",
		"accessKey": "<redacted>",
		"token": "<redacted>",
		"plain": "kept"
	}`, string(gotJSON))
}

func TestJSONDoesNotMutateInput(t *testing.T) {
	t.Parallel()

	in := map[string]any{
		"password": "secret",
		"nested":   map[string]any{"token": "abc"},
		"list":     []any{map[string]any{"secret": "def"}},
	}
	_ = JSON(in)

	assert.Equal(t, "secret", in["password"])
	assert.Equal(t, "abc", in["nested"].(map[string]any)["token"])
	assert.Equal(t, "def", in["list"].([]any)[0].(map[string]any)["secret"])
}

func TestMapNilAndEmpty(t *testing.T) {
	t.Parallel()

	assert.Nil(t, Map(nil))

	empty := Map(map[string]any{})
	require.NotNil(t, empty)
	assert.Empty(t, empty)
}

func TestLiterals(t *testing.T) {
	t.Parallel()

	secrets := []string{"token-abc", "abc", "", "   ", "token-abc"}
	got := Literals("value=token-abc and abc and token-abc", secrets)

	assert.Equal(t, "value=<redacted> and <redacted> and <redacted>", got)
}

func TestLiteralsAppliesLongestFirst(t *testing.T) {
	t.Parallel()

	// "Bearer tok" is longer than "tok": replacing the short form first would
	// leave "<redacted> "<redacted>" instead of one placeholder.
	got := Literals("header: Bearer tok", []string{"tok", "Bearer tok"})
	assert.Equal(t, "header: <redacted>", got)
}

func TestCredentialLiterals(t *testing.T) {
	t.Parallel()

	encoded := base64.StdEncoding.EncodeToString([]byte("admin:pw"))

	tests := []struct {
		name     string
		username string
		password string
		token    string
		want     []string
	}{
		{name: "empty inputs", want: []string{}},
		{name: "token only", token: "tok", want: []string{"tok", "Bearer tok"}},
		{
			name:     "user and pass",
			username: "admin",
			password: "pw",
			want:     []string{"pw", "admin", encoded, "Basic " + encoded},
		},
		{
			name:     "all three",
			username: "admin",
			password: "pw",
			token:    "tok",
			want:     []string{"tok", "Bearer tok", "pw", "admin", encoded, "Basic " + encoded},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, CredentialLiterals(tt.username, tt.password, tt.token))
		})
	}
}

func TestLiteralsNoSecrets(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "unchanged", Literals("unchanged", nil))
	assert.Equal(t, "unchanged", Literals("unchanged", []string{"", " "}))
	assert.Equal(t, "", Literals("", []string{"secret"}))
}

func TestText(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "URL userinfo removed",
			in:   "connect failed for https://admin:s3cr3t@spark.example.com/api/v1/version",
			want: "connect failed for https://<redacted>@spark.example.com/api/v1/version",
		},
		{
			name: "JDBC password redacted",
			in:   "jdbc:mysql://db:3306/app?user=spark&password=hunter2&useSSL=false",
			want: "jdbc:mysql://db:3306/app?user=spark&password=<redacted>&useSSL=false",
		},
		{
			name: "query token redacted",
			in:   "https://host/path?token=abc123&ok=1",
			want: "https://host/path?token=<redacted>&ok=1",
		},
		{
			name: "semicolon property redacted",
			in:   "s3://bucket/key;accessKey=AKIA123;secretKey=shhh",
			want: "s3://bucket/key;accessKey=<redacted>;secretKey=<redacted>",
		},
		{
			name: "authorization header value redacted",
			in:   "authorization: Bearer abc.def.ghi",
			want: "authorization: <redacted>",
		},
		{
			name: "benign text unchanged",
			in:   "spark.sql.shuffle.partitions=200",
			want: "spark.sql.shuffle.partitions=200",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, Text(tt.in))
		})
	}
}
