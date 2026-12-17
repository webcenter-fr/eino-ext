// Package profilesupervisor provides a profile supervisor agent factory that
// dynamically selects, at runtime, the sub-agent whose shell sandbox uses the
// right OCI base image for the task.
//
// The supervisor builds one sub-agent per detected profile (golang, node, python,
// etc.), each backed by a shell tool configured with the matching base image.
//
// Usage:
//
//	cfg := &profilesupervisor.SupervisorConfig{
//	    Model:   myModel,
//	    Workdir: "/path/to/project",
//	}
//	supervisor, err := profilesupervisor.NewProfileSupervisor(ctx, cfg)
//
//	runner := adk.NewRunner(ctx, adk.RunnerConfig{Agent: supervisor})
//	iter := runner.Run(ctx, []*schema.Message{schema.UserMessage("build the Go project")})
package profilesupervisor

## The supervisor pins the Dagger backend

`NewProfileSupervisor` selects a Dagger base image per detected profile and
forwards `SupervisorConfig.NetworkPolicy`, so it sets
`Backend: shell.BackendDagger` on every per-profile `shell.Config`. Its health
check (`Check`) does the same. The supervisor therefore keeps its per-profile
image behavior regardless of the shell component's default backend, and no
supervisor configuration migration is needed.

If you need a fixed, preinstalled Kubernetes sidecar image, do not use this
component: build one `shell` tool with the default Kubernetes backend instead.
