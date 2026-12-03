package providerrequest

// SandboxPreflightError carries a safe explanation for the run step and keeps
// the native diagnostic available for troubleshooting.
type SandboxPreflightError struct {
	OperatorMessage string
	Cause           error
}

func (e *SandboxPreflightError) Error() string { return e.Cause.Error() }

func (e *SandboxPreflightError) Unwrap() error { return e.Cause }
