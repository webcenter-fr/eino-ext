package workspace

import (
	"context"
	"os"
	"path/filepath"

	"github.com/google/uuid"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/checkup"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/fileutil"
)

// Check probes a workspace layout: the root must be a safe host directory and
// the session namespace must resolve (or fail closed as configured).
func Check(ctx context.Context, layout *Layout) checkup.Results {
	if layout == nil {
		return checkup.Results{{
			Component: "workspace",
			Status:    checkup.StatusError,
			Error:     "no workspace layout provided",
		}}
	}

	if err := fileutil.ValidateRootDir(layout.Root); err != nil {
		return checkup.Results{{
			Component: "workspace",
			Status:    checkup.StatusError,
			Error:     err.Error(),
		}}
	}

	dir, err := layout.SessionDir(ctx)
	if err != nil {
		return checkup.Results{{
			Component: "workspace",
			Status:    checkup.StatusError,
			Error:     err.Error(),
		}}
	}

	return checkup.Results{{
		Component: "workspace",
		Status:    checkup.StatusOK,
		Message:   "workspace root is valid; session namespace: " + dir,
	}}
}

// CheckStore probes a Store without requiring an ADK session: it writes and
// removes a unique hidden probe file under the base directory. The probe is
// cleaned on every path.
func CheckStore(_ context.Context, store *Store) checkup.Results {
	if store == nil {
		return checkup.Results{{
			Component: "workspace",
			Status:    checkup.StatusError,
			Error:     "no workspace store provided",
		}}
	}

	if err := fileutil.ValidateRootDir(store.baseDir); err != nil {
		return checkup.Results{{
			Component: "workspace",
			Status:    checkup.StatusError,
			Error:     err.Error(),
		}}
	}
	if err := ensureDir(store.baseDir); err != nil {
		return checkup.Results{{
			Component: "workspace",
			Status:    checkup.StatusError,
			Error:     err.Error(),
		}}
	}

	probe := filepath.Join(store.baseDir, ".workspace-checkup-"+uuid.NewString())
	if err := os.WriteFile(probe, []byte("ok"), 0o600); err != nil {
		return checkup.Results{{
			Component: "workspace",
			Status:    checkup.StatusError,
			Error:     "workspace base directory is not writable: " + err.Error(),
		}}
	}
	removeErr := os.Remove(probe)

	status, message := checkup.StatusOK, "workspace base directory is writable"
	if removeErr != nil {
		status, message = checkup.StatusError, "failed to remove the checkup probe: "+removeErr.Error()
	}
	return checkup.Results{{
		Component: "workspace",
		Status:    status,
		Message:   message,
	}}
}
