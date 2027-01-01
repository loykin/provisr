package cronjob

import (
	"fmt"
	"slices"
	"time"
	_ "time/tzdata" // Windows has no time zone database of its own

	"github.com/loykin/provisr/core/internal/job"
	"github.com/loykin/provisr/core/internal/process"
	"github.com/robfig/cron/v3"
)

// CronJobSpec defines a recurring job execution (similar to k8s CronJob)
type CronJobSpec struct {
	Name                       string                 `json:"name" mapstructure:"name"`
	Schedule                   string                 `json:"schedule" mapstructure:"schedule"`                                           // Cron expression
	JobTemplate                job.Spec               `json:"job_template" mapstructure:"job_template"`                                   // Template for created jobs
	ConcurrencyPolicy          string                 `json:"concurrency_policy" mapstructure:"concurrency_policy"`                       // "Allow", "Forbid", "Replace"
	Suspend                    *bool                  `json:"suspend" mapstructure:"suspend"`                                             // Pause scheduling
	SuccessfulJobsHistoryLimit *int32                 `json:"successful_jobs_history_limit" mapstructure:"successful_jobs_history_limit"` // Keep successful jobs (default 3)
	FailedJobsHistoryLimit     *int32                 `json:"failed_jobs_history_limit" mapstructure:"failed_jobs_history_limit"`         // Keep failed jobs (default 1)
	StartingDeadlineSeconds    *int64                 `json:"starting_deadline_seconds" mapstructure:"starting_deadline_seconds"`         // Deadline for starting job if missed
	TimeZone                   *string                `json:"time_zone" mapstructure:"time_zone"`                                         // Time zone for cron
	Lifecycle                  process.LifecycleHooks `json:"lifecycle" mapstructure:"lifecycle"`                                         // CronJob-level lifecycle hooks (applied to each scheduled job)

	// InlineConfig marks a cronjob declared directly in the main config
	// file's `[[processes]]` array (type = "cronjob"), as opposed to a file
	// in the programs directory or a cronjob created at runtime through the
	// HTTP API. See process.Spec.InlineConfig for the full rationale.
	InlineConfig bool `json:"-" mapstructure:"-"`
}

// ConcurrencyPolicy defines how to handle concurrent executions
type ConcurrencyPolicy string

const (
	ConcurrencyPolicyAllow   ConcurrencyPolicy = "Allow"   // Allow concurrent executions
	ConcurrencyPolicyForbid  ConcurrencyPolicy = "Forbid"  // Skip execution if previous is still running
	ConcurrencyPolicyReplace ConcurrencyPolicy = "Replace" // Cancel previous and start new
)

// CronJobStatus represents the current status of a cronjob
type CronJobStatus struct {
	Active             []*job.Reference `json:"active,omitempty"`               // List of currently running jobs
	LastScheduleTime   *time.Time       `json:"last_schedule_time,omitempty"`   // Last time job was scheduled
	LastSuccessfulTime *time.Time       `json:"last_successful_time,omitempty"` // Last time job completed successfully
}

// GetDefaults applies default values to the spec
func (s *CronJobSpec) GetDefaults() {
	if s.ConcurrencyPolicy == "" {
		s.ConcurrencyPolicy = string(ConcurrencyPolicyAllow)
	}
	if s.Suspend == nil {
		suspend := false
		s.Suspend = &suspend
	}
	if s.SuccessfulJobsHistoryLimit == nil {
		limit := int32(3)
		s.SuccessfulJobsHistoryLimit = &limit
	}
	if s.FailedJobsHistoryLimit == nil {
		limit := int32(1)
		s.FailedJobsHistoryLimit = &limit
	}

	// Apply defaults to job template
	s.JobTemplate.GetDefaults()
}

// timetable is a schedule in its time zone.
type timetable struct {
	schedule cron.Schedule
	zone     *time.Location
}

func (t timetable) after(now time.Time) time.Time { return t.schedule.Next(now.In(t.zone)) }

// parser accepts the usual five fields, and one for seconds in front of them.
var parser = cron.NewParser(cron.SecondOptional | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// timetable reads the schedule. It is the only place that does.
func (s *CronJobSpec) timetable() (timetable, error) {
	schedule, err := parser.Parse(s.Schedule)
	if err != nil {
		return timetable{}, fmt.Errorf("invalid cron schedule %q: %w", s.Schedule, err)
	}
	zone := time.Local
	if s.TimeZone != nil && *s.TimeZone != "" {
		if zone, err = time.LoadLocation(*s.TimeZone); err != nil {
			return timetable{}, fmt.Errorf("invalid time_zone %q: %w", *s.TimeZone, err)
		}
	}
	return timetable{schedule, zone}, nil
}

// Validate validates the cronjob spec
func (s *CronJobSpec) Validate() error {
	if s.Name == "" {
		return fmt.Errorf("cronjob name is required")
	}
	if s.Schedule == "" {
		return fmt.Errorf("cronjob schedule is required")
	}

	if _, err := s.timetable(); err != nil {
		return err
	}

	// Validate concurrency policy. Empty is accepted here (meaning "unset")
	// since callers may validate before GetDefaults runs — e.g. config
	// loading validates immediately after decoding, and CreateCronJob
	// validates before constructing the CronJob that applies defaults.
	switch ConcurrencyPolicy(s.ConcurrencyPolicy) {
	case "", ConcurrencyPolicyAllow, ConcurrencyPolicyForbid, ConcurrencyPolicyReplace:
		// Valid
	default:
		return fmt.Errorf("invalid concurrency policy %q", s.ConcurrencyPolicy)
	}

	// Validate job template
	if err := s.JobTemplate.Validate(); err != nil {
		return fmt.Errorf("invalid job template: %w", err)
	}

	// Validate cronjob-level lifecycle hooks
	if err := s.Lifecycle.Validate(); err != nil {
		return fmt.Errorf("cronjob %q: lifecycle validation failed: %w", s.Name, err)
	}

	return nil
}

// CreateJobFromTemplate creates a job.Spec from the CronJob template, merging lifecycle hooks
func (s *CronJobSpec) CreateJobFromTemplate(jobName string) job.Spec {
	// Copy the job template
	jobSpec := s.JobTemplate
	jobSpec.Name = jobName

	// Merge lifecycle hooks: CronJob hooks take precedence over JobTemplate hooks
	if s.Lifecycle.HasAnyHooks() {
		// Start with JobTemplate lifecycle hooks
		mergedLifecycle := jobSpec.Lifecycle.DeepCopy()

		// Merge CronJob-level hooks (CronJob hooks take precedence)
		if len(s.Lifecycle.PreStart) > 0 {
			mergedLifecycle.PreStart = slices.Concat(s.Lifecycle.PreStart, mergedLifecycle.PreStart)
		}
		if len(s.Lifecycle.PostStart) > 0 {
			mergedLifecycle.PostStart = slices.Concat(mergedLifecycle.PostStart, s.Lifecycle.PostStart)
		}
		if len(s.Lifecycle.PreStop) > 0 {
			mergedLifecycle.PreStop = slices.Concat(s.Lifecycle.PreStop, mergedLifecycle.PreStop)
		}
		if len(s.Lifecycle.PostStop) > 0 {
			mergedLifecycle.PostStop = slices.Concat(mergedLifecycle.PostStop, s.Lifecycle.PostStop)
		}

		jobSpec.Lifecycle = mergedLifecycle
	}

	return jobSpec
}
