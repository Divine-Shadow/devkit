package fleetmode

// ResourceDiagnostic contains only fixed stage/API names and numeric native
// status. It never carries stderr, exception text, credentials or new authority.
type ResourceDiagnostic struct {
	Stage          string  `json:"stage"`
	Phase          string  `json:"phase,omitempty"`
	API            string  `json:"api,omitempty"`
	NativeError    *uint32 `json:"nativeError,omitempty"`
	NativeResult   *uint64 `json:"nativeResult,omitempty"`
	HelperOutcome  string  `json:"helperOutcome,omitempty"`
	HelperExitCode *int    `json:"helperExitCode,omitempty"`
	CleanupOutcome string  `json:"cleanupOutcome,omitempty"`
}

type volumeDiagnosticRecorder struct{ first *ResourceDiagnostic }

func (r *volumeDiagnosticRecorder) note(stage, api string, code *uint32, value *uint64) {
	if r.first == nil {
		r.first = &ResourceDiagnostic{Stage: stage, API: api, NativeError: code, NativeResult: value}
	}
}
func (r *volumeDiagnosticRecorder) failed(phase string) {
	if r.first == nil {
		r.first = &ResourceDiagnostic{Stage: phase}
	}
	if r.first.Phase == "" {
		r.first.Phase = phase
	}
}
