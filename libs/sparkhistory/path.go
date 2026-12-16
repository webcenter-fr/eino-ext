package sparkhistory

import (
	"net/url"
	"regexp"
	"strconv"

	"emperror.dev/errors"
)

// Fixed Spark History Server v1 paths. Every request is a GET.
const (
	pathVersion = "/version"

	pathApplications            = "/applications"
	pathApplicationJobs         = "/jobs"
	pathApplicationStages       = "/stages"
	pathApplicationExecutors    = "/executors"
	pathApplicationAllExecutors = "/allexecutors"
	pathApplicationSQL          = "/sql"
	pathApplicationEnvironment  = "/environment"
	pathApplicationStreaming    = "/streaming/statistics"
	pathApplicationBatches      = "/streaming/batches"
	pathApplicationReceivers    = "/streaming/receivers"
)

var identifierPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,255}$`)

// ValidateIdentifier rejects unsafe Spark identifiers before any request. It
// permits letters, digits, dot, underscore, colon and hyphen, never a slash,
// percent, query/fragment delimiter, control character or whitespace.
func ValidateIdentifier(kind, value string, required bool) error {
	if value == "" {
		if required {
			return errors.Errorf("invalid %s: a non-empty identifier is required", kind)
		}
		return nil
	}
	if !identifierPattern.MatchString(value) {
		return errors.Errorf("invalid %s: must match %s", kind, identifierPattern.String())
	}
	return nil
}

func validateRef(ref ApplicationRef) error {
	if err := ValidateIdentifier("application ID", ref.ApplicationID, true); err != nil {
		return err
	}
	return ValidateIdentifier("application attempt ID", ref.AttemptID, false)
}

func validateNumericID(kind string, value int64) error {
	if value < 0 {
		return errors.Errorf("invalid %s: must be >= 0", kind)
	}
	return nil
}

// appScopedPath returns a fixed path template and its Resty path parameters,
// including the optional application attempt segment.
func appScopedPath(ref ApplicationRef, suffix string, extra map[string]string) (string, map[string]string) {
	template := "/applications/{applicationID}"
	params := make(map[string]string, 2+len(extra))
	params["applicationID"] = ref.ApplicationID
	if ref.AttemptID != "" {
		template += "/{attemptID}"
		params["attemptID"] = ref.AttemptID
	}
	for key, value := range extra {
		params[key] = value
	}
	return template + suffix, params
}

// stageAttemptPath returns the fixed path for a stage attempt plus any suffix.
func stageAttemptPath(ref ApplicationRef, stageID, stageAttemptID int64, suffix string) (string, map[string]string) {
	return appScopedPath(ref, "/stages/{stageID}/{stageAttemptID}"+suffix, map[string]string{
		"stageID":        formatID(stageID),
		"stageAttemptID": formatID(stageAttemptID),
	})
}

func formatID(value int64) string {
	return strconv.FormatInt(value, 10)
}

func setString(values url.Values, key, value string) {
	if value != "" {
		values.Set(key, value)
	}
}

func setPositiveInt(values url.Values, key string, value int) {
	if value > 0 {
		values.Set(key, strconv.Itoa(value))
	}
}

func setBool(values url.Values, key string, value bool) {
	values.Set(key, strconv.FormatBool(value))
}
