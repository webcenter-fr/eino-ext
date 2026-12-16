package sparkhistory

import (
	"testing"
	"time"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseSparkTime(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		value   string
		want    time.Time
		wantErr bool
	}{
		{
			name:  "Spark GMT layout",
			value: "2024-01-31T12:34:56.789GMT",
			want:  time.Date(2024, 1, 31, 12, 34, 56, 789000000, time.UTC),
		},
		{
			name:  "RFC3339 with offset normalized to UTC",
			value: "2024-01-31T13:34:56.789+01:00",
			want:  time.Date(2024, 1, 31, 12, 34, 56, 789000000, time.UTC),
		},
		{
			name:  "RFC3339Nano",
			value: "2024-01-31T12:34:56.123456789Z",
			want:  time.Date(2024, 1, 31, 12, 34, 56, 123456789, time.UTC),
		},
		{name: "empty", value: "", wantErr: true},
		{name: "garbage", value: "yesterday", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := ParseSparkTime(tt.value)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.True(t, tt.want.Equal(got), "want %s, got %s", tt.want, got)
			assert.Equal(t, time.UTC, got.Location())
		})
	}
}

func TestSparkTimestampJSON(t *testing.T) {
	t.Parallel()

	var decoded struct {
		Start SparkTimestamp  `json:"start"`
		End   *SparkTimestamp `json:"end"`
	}
	require.NoError(t, json.Unmarshal([]byte(`{"start":"2024-01-31T12:34:56.789GMT","end":null}`), &decoded))
	assert.Equal(t, time.Date(2024, 1, 31, 12, 34, 56, 789000000, time.UTC), decoded.Start.Time)
	assert.Nil(t, decoded.End)

	encoded, err := json.Marshal(decoded)
	require.NoError(t, err)
	assert.JSONEq(t, `{"start":"2024-01-31T12:34:56.789Z","end":null}`, string(encoded))

	var invalid struct {
		Start SparkTimestamp `json:"start"`
	}
	require.Error(t, json.Unmarshal([]byte(`{"start":"not-a-date"}`), &invalid))
	require.Error(t, json.Unmarshal([]byte(`{"start":123}`), &invalid))
}

func TestFormatDateParam(t *testing.T) {
	t.Parallel()

	tests := []struct {
		value   string
		want    string
		wantErr bool
	}{
		{value: "", want: ""},
		{value: "2024-01-31", want: "2024-01-31"},
		{value: "2024-01-31T13:00:00+01:00", want: "2024-01-31T12:00:00.000GMT"},
		{value: "2024-01-31T12:00:00.5Z", want: "2024-01-31T12:00:00.500GMT"},
		{value: "31/01/2024", wantErr: true},
	}

	for _, tt := range tests {
		got, err := FormatDateParam(tt.value)
		if tt.wantErr {
			require.Error(t, err)
			continue
		}
		require.NoError(t, err)
		assert.Equal(t, tt.want, got)
	}
}

func TestValidateDateRange(t *testing.T) {
	t.Parallel()

	require.NoError(t, validateDateRange("start date", "", "2024-01-31"))
	require.NoError(t, validateDateRange("start date", "2024-01-01", "2024-02-01"))
	require.NoError(t, validateDateRange("start date", "2024-01-01", "2024-01-01"))
	require.Error(t, validateDateRange("start date", "2024-02-01", "2024-01-01"))
	require.Error(t, validateDateRange("start date", "nope", "2024-01-01"))
}
