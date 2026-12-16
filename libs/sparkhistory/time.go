package sparkhistory

import (
	"time"

	"emperror.dev/errors"
	"github.com/goccy/go-json"
)

// sparkTimestampLayout is the date format the Spark History Server emits for
// java.util.Date fields, for example "2024-01-31T12:34:56.789GMT".
const sparkTimestampLayout = "2006-01-02T15:04:05.000GMT"

// sparkDateOnlyLayout is the date-only form accepted by the query helpers.
const sparkDateOnlyLayout = "2006-01-02"

// SparkTimestamp decodes a Spark History Server date into UTC. It accepts the
// Spark "yyyy-MM-dd'T'HH:mm:ss.SSS'GMT'" form and RFC3339/RFC3339Nano. It
// marshals as a UTC RFC3339Nano string.
type SparkTimestamp struct {
	time.Time
}

// UnmarshalJSON decodes a Spark timestamp string. A JSON null is treated as the
// zero time so optional absent dates stay explicit.
func (t *SparkTimestamp) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		t.Time = time.Time{}
		return nil
	}
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return errors.Wrap(err, "invalid Spark timestamp")
	}
	parsed, err := ParseSparkTime(raw)
	if err != nil {
		return err
	}
	t.Time = parsed
	return nil
}

// MarshalJSON emits the timestamp as a UTC RFC3339Nano string.
func (t SparkTimestamp) MarshalJSON() ([]byte, error) {
	return json.Marshal(t.UTC().Format(time.RFC3339Nano))
}

// ParseSparkTime parses a Spark History Server date, accepting the Spark
// "yyyy-MM-dd'T'HH:mm:ss.SSS'GMT'" form and RFC3339/RFC3339Nano. The result is
// always in UTC.
func ParseSparkTime(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, errors.New("empty Spark timestamp")
	}
	if parsed, err := time.Parse(sparkTimestampLayout, value); err == nil {
		return parsed.UTC(), nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, errors.Wrap(err, "invalid Spark timestamp")
	}
	return parsed.UTC(), nil
}

// FormatDateParam normalizes a date filter for the Spark History Server. A
// date-only value (YYYY-MM-DD) is returned unchanged; an RFC3339 value is
// converted to the SHS UTC form "yyyy-MM-dd'T'HH:mm:ss.SSSGMT".
func FormatDateParam(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if _, err := time.Parse(sparkDateOnlyLayout, value); err == nil {
		return value, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return "", errors.Wrap(err, "invalid date: use YYYY-MM-DD or RFC3339")
	}
	return parsed.UTC().Format(sparkTimestampLayout), nil
}

// validateDateRange rejects a min/max pair where min is after max.
func validateDateRange(kind, minValue, maxValue string) error {
	if minValue == "" || maxValue == "" || minValue == maxValue {
		return nil
	}
	minTime, err := parseDateParamAsTime(minValue)
	if err != nil {
		return errors.Wrapf(err, "invalid %s minimum date", kind)
	}
	maxTime, err := parseDateParamAsTime(maxValue)
	if err != nil {
		return errors.Wrapf(err, "invalid %s maximum date", kind)
	}
	if minTime.After(maxTime) {
		return errors.Errorf("%s minimum date %q is after maximum date %q", kind, minValue, maxValue)
	}
	return nil
}

func parseDateParamAsTime(value string) (time.Time, error) {
	if parsed, err := time.Parse(sparkDateOnlyLayout, value); err == nil {
		return parsed.UTC(), nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, errors.Wrap(err, "invalid date")
	}
	return parsed.UTC(), nil
}
