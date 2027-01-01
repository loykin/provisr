package process

import "time"

// Status mirrors process.Status to avoid import cycle; kept minimal for internal use.
type Status struct {
	Name        string    `json:"name"`
	Running     bool      `json:"running"`
	PID         int       `json:"pid"`
	StartedAt   time.Time `json:"started_at"`
	StoppedAt   time.Time `json:"stopped_at"`
	ExitErr     error     `json:"exit_error,omitempty"`
	DetectedBy  string    `json:"detected_by"`
	Restarts    uint32    `json:"restarts"`
	State       string    `json:"state"`       // stopped, starting, running, stopping, or restarting: ended, and waiting to be started again
	Provisioned bool      `json:"provisioned"` // declared in the main config file's [[processes]] array; see Spec.InlineConfig
}
