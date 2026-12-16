package sparkhistory

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateIdentifier(t *testing.T) {
	t.Parallel()

	valid := []string{
		"application_1700000000000_0001",
		"app-1",
		"app.1",
		"app:1",
		"0",
		"1",
	}
	for _, value := range valid {
		require.NoError(t, ValidateIdentifier("application ID", value, true), value)
	}

	require.NoError(t, ValidateIdentifier("attempt ID", "", false))
	require.Error(t, ValidateIdentifier("attempt ID", "", true))

	invalid := []string{
		"../version",
		"foo/bar",
		"foo%2Fbar",
		"foo%",
		"foo?x=y",
		"foo#x",
		`foo\bar`,
		"foo bar",
		"foo\tbar",
		"foo\nbar",
		".hidden",
		"-leading",
		"_leading",
		strings.Repeat("x", 257),
	}
	for _, value := range invalid {
		assert.Error(t, ValidateIdentifier("application ID", value, true), value)
	}
}

func TestAppScopedPath(t *testing.T) {
	t.Parallel()

	path, params := appScopedPath(ApplicationRef{ApplicationID: "application_1_0001"}, "/stages", nil)
	assert.Equal(t, "/applications/{applicationID}/stages", path)
	assert.Equal(t, map[string]string{"applicationID": "application_1_0001"}, params)

	path, params = appScopedPath(ApplicationRef{ApplicationID: "application_1_0001", AttemptID: "2"}, "/jobs", nil)
	assert.Equal(t, "/applications/{applicationID}/{attemptID}/jobs", path)
	assert.Equal(t, map[string]string{"applicationID": "application_1_0001", "attemptID": "2"}, params)
}

func TestValidateNumericID(t *testing.T) {
	t.Parallel()

	require.NoError(t, validateNumericID("stage ID", 0))
	require.NoError(t, validateNumericID("stage ID", 42))
	require.Error(t, validateNumericID("stage ID", -1))
}

func TestFormatID(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "0", formatID(0))
	assert.Equal(t, "123", formatID(123))
}
