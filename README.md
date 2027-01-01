# provisr

![CodeQL](https://github.com/loykin/provisr/actions/workflows/codeql.yml/badge.svg)
[![Trivy](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/loykin/provisr/gh-pages/shields/trivy.json&cacheSeconds=60)](https://raw.githubusercontent.com/loykin/provisr/gh-pages/shields/trivy.json)

Go process supervisor — embeddable library or standalone daemon, single binary, no Python, no containers.

## Why provisr exists

provisr started from two needs:

1. **An embeddable process supervision library for Go.** If you want start/stop/restart/health-check logic inside your own binary — not as a sidecar or external daemon — provisr/core is a library you can import directly.

2. **A lightweight standalone daemon with no runtime dependencies.** A single Go binary, no external runtime required, deployable anywhere Go binaries run.

## When to use provisr

provisr is not trying to replace host-level service managers like `systemd`.

Its focus is application-owned process orchestration: letting a Go program spawn, monitor, retry, schedule, and coordinate child processes directly from inside the application.

That makes it a better fit for app-level workers, AI/ML inference processes, batch jobs, and DAG-style pipelines where process control is part of the application logic rather than host configuration.

## Install

```shell
# CLI binary
go install github.com/loykin/provisr/cmd/provisr@latest

# Library — lightweight core module
go get github.com/loykin/provisr/core

# Library — full module (HTTP API, auth, history)
go get github.com/loykin/provisr
```

## Features

- **Process management**: Start/stop/status for processes and multiple instances
- **Auto-restart**: Configurable retry logic with intervals and failure detection
- **Lifecycle hooks**: Kubernetes-style hooks (pre_start, post_start, pre_stop, post_stop) with failure modes
- **Job execution**: Kubernetes-style Jobs for one-time tasks with parallelism and retry logic
- **Process dependencies**: Start required processes before their dependents
- **Cron scheduling**: Kubernetes-style CronJobs for recurring tasks
- **Process groups**: Manage related processes together with scaling support
- **HTTP API**: RESTful API with JSON I/O, embeddable in Gin/Echo applications
- **Web UI**: Single-page app served at `/ui`, embedded in the same binary — manage processes, jobs, cronjobs, and groups without a separate deploy
- **Metrics**: Prometheus metrics for monitoring processes, jobs, and cronjobs
- **Output streaming**: Inject `io.Writer` into `Spec.Log.File.StdoutWriter` / `StderrWriter` for real-time output capture
- **Configuration**: TOML/YAML/JSON config with startup reconciliation and PID-file recovery
- **Security**: TLS support, input validation, and secure PID management
- **Lightweight core**: `github.com/loykin/provisr/core` for embedding without gin, jwt, or database deps

## Web UI

`provisr serve` embeds a web UI in the same binary, served at `/ui` — no
separate frontend deploy. Manage processes, jobs, cronjobs, groups, and users
from the browser; everything goes through the same HTTP API described below.

![provisr Processes page](docs/images/ui-processes.png)

## Using as a Library

provisr exposes separate packages so applications can keep the compiled
dependency graph appropriate to their use case:

| Module | Use case | Extra deps |
|--------|----------|------------|
| `github.com/loykin/provisr/core` | Embed process/job control only | cron, gopsutil |
| `github.com/loykin/provisr` | Full orchestrator (HTTP API, auth, config, history) | gin, jwt, sqlite, postgres, ClickHouse, OpenSearch |

### Lightweight embedding (core only)

```go
import "github.com/loykin/provisr/core"

mgr := core.New()
mgr.Register(core.Spec{Name: "notebook", Command: "jupyter notebook --no-browser"})
mgr.Start("notebook")
```

```shell
go get github.com/loykin/provisr/core
```

### Full orchestrator

```go
import "github.com/loykin/provisr"

mgr := provisr.New()
// HTTP API, config loading, history backends, auth — all available
```

```shell
go get github.com/loykin/provisr
```

## Quick Start

### Basic Process Management

With a configured daemon running and an authenticated CLI session:

```shell
# Register through the daemon; registration starts the process immediately
provisr register --name demo --command "sleep 10" --api-url http://localhost:8080/api
provisr status --name demo
provisr stop --name demo
provisr start --name demo
```

### Config-driven Workflow

```shell
# Start daemon with configuration file
provisr serve config/config.toml

# Login with admin credentials
provisr login --username admin  # Password will be prompted securely

# Manage process groups
provisr group-start --group backend
provisr group-stop --group backend
```

### Process Registration

```shell
# Register processes
provisr register --name web --command "python app.py" --work-dir /app
provisr register-file --file ./process-config.json

# Remote registration
provisr register --name api --command "./server" --api-url http://remote:8080/api

# Remove processes
provisr unregister --name web
```

## Testing

### Unit Tests

```shell
# Run unit tests
make test-unit
# or
go test -v ./...
```

### Integration Tests

```shell
# Run integration tests
make test-integration
# or
./scripts/simple-test.sh
```

### All Tests (CI)

```shell
# Run all tests including unit and integration
make test
# or for full CI pipeline
make ci
```

## HTTP API

### Endpoints

- `POST /api/register` - Persist, register, and start a process from a JSON spec
- `POST /api/start` - Start an existing process (query: name)
- `GET /api/status` - Get process status (query: name, base, or wildcard)
- `POST /api/stop` - Stop processes (query: name, base, or wildcard)

### Examples

```shell
# Register and start multiple instances
curl -X POST localhost:8080/api/register \
  -H 'Content-Type: application/json' \
  -d '{"name":"demo","command":"echo hello","instances":2}'

# Stop and start an existing process
curl -X POST 'localhost:8080/api/stop?name=demo'
curl -X POST 'localhost:8080/api/start?name=demo'

# Check status
curl 'localhost:8080/api/status?base=demo'

# Stop with wildcard
curl -X POST 'localhost:8080/api/stop?wildcard=demo-*'
```

### Server Configuration

```toml
[server]
listen = ":8080"
base_path = "/api"

[daemon]
pid_file = "/var/run/provisr.pid"
log_file = "/var/log/provisr.log"
```

```shell
# Start server
provisr serve config/config.toml

# Start as daemon
provisr serve config/config.toml --daemonize
```

## Authentication

Provisr uses username/password authentication to issue JWT access tokens for
the HTTP API and CLI sessions:

### Authentication Methods

- **Username/password login**: Credentials are exchanged for a JWT token
- **JWT Tokens**: JSON Web Tokens for stateless authentication

### Configuration

Enable authentication in your `config.toml`:

```toml
[server.auth]
enabled = true
jwt_secret = "your-secret-key-change-this-in-production"
token_ttl = "24h"

[server.auth.store]
type = "sqlite"
path = "auth.db"
migrate = true
```

Create the first administrator through `POST /api/auth/bootstrap`; credentials
are not stored in the config file.

### CLI Session Management

The `provisr login` command provides persistent session management:

```shell
# Login with username/password
provisr login --username=admin --password=secret

# Login to remote server
provisr login --server-url=http://remote:8080/api --username=admin --password=secret

# Use authenticated commands (session is automatically used)
provisr status
provisr start --name=myapp
provisr stop --name=myapp

# Check session status
cat ~/.provisr/session.json

# Logout when done
provisr logout
```

### User Management

```shell
# Create users
provisr auth user create --username=operator --password=secret --roles=operator

# List users
provisr auth user list
```

### HTTP API Authentication

```shell
# Login via API
curl -X POST localhost:8080/api/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"method":"basic","username":"admin","password":"secret"}'

# Use JWT token
curl -H "Authorization: Bearer <jwt-token>" http://localhost:8080/api/status

```

### Session Security

- Sessions stored in `~/.provisr/session.json` with 0600 permissions
- Automatic token expiration and cleanup
- Server URL validation prevents token reuse on wrong servers
- Support for multiple server sessions (logout and login to switch)

## Authentication Storage

Authentication data can use either supported database backend:

### Supported Backends

- **SQLite**: File-based database (default)
- **PostgreSQL**: Production-ready relational database

### Features

- **User Persistence**: Authentication users and roles
- **Migration Control**: Optional schema migration on startup
- **Connection Pooling**: Configurable connection limits

## Configuration

Provisr configuration files support `process` and `cronjob` entries. CronJobs
contain a Job template; standalone Jobs are created through the Go or HTTP API.
Configuration entries can be defined in:
- Main config file under `[[processes]]` sections
- Individual files in the programs directory (TOML/YAML/JSON)

### Process Example

```toml
# Long-running process
type = "process"
[spec]
name = "web"
command = "sh -c 'while true; do echo web; sleep 2; done'"
priority = 10
depends_on = ["database"]
```

`depends_on` references registered processes. Starting `web` starts any stopped
dependencies first and only continues after each dependency reports running.
References may use an exact process name or the base name of a multi-instance
process. Dependency cycles and missing processes are rejected.

`provisr serve` starts processes in ascending order of `priority`, and those with
the same priority by name. Dependencies come first whatever their priority.

### Stopping and Restarting

A process is stopped together with the children it started. They are asked to
terminate, have until the end of the wait time to clean up, and are then killed.
If a process ends on its own, its remaining children get five seconds.

| Setting            | Meaning                                                                 |
|--------------------|-------------------------------------------------------------------------|
| `auto_restart`     | Start the process again whenever it ends without being stopped          |
| `restart_interval` | Time between automatic restarts (default `3s`); the first is immediate  |
| `start_duration`   | How long the process must stay up for the start to count as successful  |
| `retry_count`      | With `auto_restart`: give up after this many failed starts in a row (`0`: never). A crash after a successful start does not count |
| `retry_interval`   | Time between those retries (default: `restart_interval`)                |
| `detached`         | Keep the process running when `provisr serve` ends                      |

When `provisr serve` is terminated, even while it is still starting up, it stops
every process except detached ones. Async hooks get three seconds to finish. If
its port is taken, it starts no process at all.

The port is open from the beginning, but requests are answered only once all
processes were started. Allow for `start_duration` and `pre_start` hooks in the
timeout of a health check.
Those, and processes left behind by a crash of provisr, are found again through
their PID file at the next start. The exit code of such a process is unknown,
and on Windows its children are not stopped with it.

A child that moves to another process group or session (Unix), or that breaks
away from its job object (Windows), is out of reach of provisr.

A process that ended and waits to be started again has the state `restarting`.
Stopping it cancels the restart.

### History Delivery

History stores never delay a process. Each store has a queue of 1024 events of
its own. Events are lost, with a warning in the log, when a store falls further
behind than that, when it does not take an event within 10 seconds, or when it
has not caught up 5 seconds after `provisr serve` stopped its processes.

### Multiple Instances

With `instances = 3` the process `web` runs as `web-1`, `web-2` and `web-3`. Each
one has files of its own: `web.pid` becomes `web-1.pid`, and a `stdout_path` of
`out.log` becomes `out-1.log`.

In the HTTP API, `base=web` means exactly these instances. Use a pattern such as
`wildcard=web*` for everything that starts with `web`. The same holds for
`depends_on` and groups: `web` means all of its instances and nothing else.

Stop such a process before upgrading from a version in which all instances
shared `web.pid`; otherwise they are not found again and are started twice.

### CronJob Example

```toml
# Recurring scheduled job
type = "cronjob"
[spec]
name = "daily-backup"
schedule = "0 2 * * *"                    # Run at 2 AM every day
concurrency_policy = "Forbid"             # Don't allow concurrent executions
successful_jobs_history_limit = 3         # Keep 3 successful job records
failed_jobs_history_limit = 1             # Keep 1 failed job record

[spec.job_template]
name = "backup-job"
command = "bash /scripts/backup.sh"
parallelism = 1
completions = 1
backoff_limit = 2
restart_policy = "OnFailure"
active_deadline_seconds = 7200            # 2 hour timeout
```

A cronjob runs on its schedule or when triggered, never just because the daemon
starts. It is not a process, so `depends_on` and groups cannot refer to it. The
API does not accept a process and a cronjob with the same name, as both are
stored under their name in the programs directory.

Groups reference process names:

```toml
[[groups]]
name = "webstack"
members = ["web", "api"]
```

### Config-managed Processes Are Read-only via the API

A process or cronjob declared inline in the main config file's `[[processes]]`
array is considered config-managed: `POST /api/update`, `POST /api/unregister`,
and the equivalent cronjob endpoints (`update`, `delete`, `suspend`, `resume`)
refuse to touch it and return `409 Conflict`. Only `start`/`stop`/`trigger`
still work. To change or remove one of these, edit the config file and
restart the daemon — the same rule the CLI's local `provisr unregister`
already enforced.

Processes and cronjobs defined as individual files in the programs directory,
or registered at runtime through `POST /api/register` / `POST /api/cronjobs`,
are unaffected — they remain fully manageable through the API, and
unregistering one removes its program file too.

## Jobs and CronJobs

Provisr implements Kubernetes-style Jobs and CronJobs for task execution and scheduling.

### Jobs

Jobs are used for one-time task execution with support for:

- **Parallelism**: Run multiple instances concurrently
- **Completions**: Specify required number of successful completions
- **Backoff limit**: Configure retry attempts for failed instances
- **Restart policies**: `Never` or `OnFailure`
- **Completion modes**: `NonIndexed` (default) or `Indexed`
- **Timeouts**: Active deadline for job execution
- **TTL**: Automatic cleanup after completion

#### Job Spec Fields

| Field                        | Type     | Description                                       |
|------------------------------|----------|---------------------------------------------------|
| `name`                       | string   | Job name (required)                               |
| `command`                    | string   | Command to execute (required)                     |
| `work_dir`                   | string   | Working directory                                 |
| `env`                        | []string | Environment variables                             |
| `parallelism`                | int32    | Number of parallel instances (default: 1)         |
| `completions`                | int32    | Required successful completions (default: 1)      |
| `backoff_limit`              | int32    | Maximum retry attempts (default: 6)               |
| `completion_mode`            | string   | "NonIndexed" or "Indexed" (default: "NonIndexed") |
| `restart_policy`             | string   | "Never" or "OnFailure"; both behave the same       |
| `active_deadline_seconds`    | int64    | Job timeout in seconds                            |
| `ttl_seconds_after_finished` | int32    | Auto-cleanup delay                                |

The processes of a job are named `<job>-0`, `<job>-1` and so on, and get their
number as `JOB_COMPLETION_INDEX`. A failed run is repeated after one second,
with the same number in `Indexed` mode and with the next one otherwise, until
more than `backoff_limit` runs have failed.

A job is finished once all of its processes have ended, also when it is deleted
or exceeds its deadline. With `ttl_seconds_after_finished` it then disappears
from the list after that time.
### CronJobs

CronJobs schedule Jobs to run periodically with support for:

- **Cron expressions**: Standard cron syntax or `@every` shortcuts
- **Concurrency policies**: Control overlapping executions
- **History limits**: Manage job record retention
- **Timezone support**: Schedule in specific timezones
- **Suspension**: Temporarily pause scheduling

#### CronJob Configuration Fields

| Field                           | Type    | Description                                        |
|---------------------------------|---------|----------------------------------------------------|
| `name`                          | string  | CronJob name (required)                            |
| `schedule`                      | string  | Cron expression or @every (required)               |
| `job_template`                  | JobSpec | Template for created jobs (required)               |
| `concurrency_policy`            | string  | "Allow", "Forbid", or "Replace" (default: "Allow") |
| `suspend`                       | bool    | Pause scheduling (default: false)                  |
| `successful_jobs_history_limit` | int32   | Keep successful jobs (default: 3)                  |
| `failed_jobs_history_limit`     | int32   | Keep failed jobs (default: 1)                      |
| `starting_deadline_seconds`     | int64   | Skip a run that would start later than this        |
| `time_zone`                     | string  | Timezone for schedule (default: local time)        |

An update applies from the next run on; a job that is running finishes with the
old settings. Deleting a cronjob stops its jobs and removes them, including the
finished ones. Jobs beyond the history limits are removed as well.

With `Replace` the next job starts once the previous one has ended. With `Forbid`
a manual trigger fails while a job is running. Runs that were due while provisr
was not running are not made up for.

#### Schedule Examples

```
# Cron expressions
"0 2 * * *"        # Daily at 2 AM
"0 */4 * * *"      # Every 4 hours
"0 9 * * 1-5"      # Weekdays at 9 AM
"*/30 * * * * *"   # Every 30 seconds (optional field for seconds)

# @every shortcuts
"@every 30s"       # Every 30 seconds
"@every 5m"        # Every 5 minutes
"@every 1h"        # Every hour
"@every 24h"       # Every 24 hours
```

### Job and CronJob Management

Use the programmatic API for dynamic job management:

```go
package main

import (
	"fmt"
	"time"
	"github.com/loykin/provisr"
)

func main() {
	mgr := provisr.New()
	jobMgr := provisr.NewJobManager(mgr)
	scheduler := provisr.NewCronScheduler(jobMgr)

	jobSpec := provisr.JobSpec{
		Name:        "my-job",
		Command:     "echo 'Hello from job!'",
		Parallelism: int32Ptr(2),
		Completions: int32Ptr(2),
	}

	err := jobMgr.CreateJob(jobSpec)
	if err != nil {
		panic(err)
	}

	// Monitor job status
	for {
		status, exists := jobMgr.GetJob("my-job")
		if !exists {
			break
		}
		if status.Phase == "Succeeded" || status.Phase == "Failed" {
			fmt.Printf("Job completed: %s\n", status.Phase)
			break
		}
		time.Sleep(1 * time.Second)
	}

	// Create a cronjob
	cronSpec := provisr.CronJob{
		Name:        "my-cronjob",
		Schedule:    "@every 10s",
		JobTemplate: jobSpec,
	}

	err = scheduler.Add(cronSpec)
	if err != nil {
		panic(err)
	}
}

func int32Ptr(i int32) *int32 { return &i }
```

See the `examples/` directory for complete working examples of Jobs and CronJobs.

## Lifecycle Hooks

Provisr supports Kubernetes-style lifecycle hooks that allow you to run commands at specific points in a process, job, or cronjob lifecycle.

### Hook Phases

- **PreStart**: Run before the main process starts (blocking by default)
- **PostStart**: Run after the main process starts (can be async)
- **PreStop**: Run before stopping the main process (blocking by default)
- **PostStop**: Run after the main process stops for good: it was asked to stop, or it ended and `auto_restart` is off (blocking by default)

### Hook Configuration

| Field          | Type   | Description                                  | Default    |
|----------------|--------|----------------------------------------------|------------|
| `name`         | string | Hook name (required)                         | -          |
| `command`      | string | Command to execute (required)                | -          |
| `failure_mode` | string | `fail`, `ignore`, or `retry`                 | `fail`     |
| `run_mode`     | string | `blocking` or `async`                        | `blocking` |
| `timeout`      | string | Hook execution timeout (e.g. `30s`, `5m`)   | `30s`      |

#### Failure Modes

- **fail**: Stop the operation if hook fails (default)
- **ignore**: Continue despite hook failure
- **retry**: Retry the hook once, then fail if still failing

#### Run Modes

- **blocking**: Wait for hook to complete before continuing (default)
- **async**: Start hook and continue immediately (useful for notifications)

### Shell and Environment

Hook commands always run through the shell of the operating system: `/bin/sh` on
Unix and `cmd` on Windows. To use another shell on Windows, name it and use
double quotes, for example `sh -c "echo ready && ./notify.sh"`.

A hook receives the full environment of its process, including global variables,
overridden by its own `env`.

Processes that a hook leaves in the background end with the hook. Register a
long-running program as a process of its own instead. An async hook may run
until its `timeout`.

### Process Lifecycle Hooks

```toml
type = "process"
[spec]
name = "web-app"
command = "python app.py"
auto_restart = true

[spec.lifecycle]
[[spec.lifecycle.pre_start]]
name = "check-dependencies"
command = "curl -f http://database:5432/health"
failure_mode = "fail"
run_mode = "blocking"
timeout = "30s"

[[spec.lifecycle.pre_start]]
name = "migrate-database"
command = "python manage.py migrate"
failure_mode = "fail"
run_mode = "blocking"

[[spec.lifecycle.post_start]]
name = "warmup-cache"
command = "curl -X POST http://localhost:8080/api/warmup"
failure_mode = "ignore"
run_mode = "async"

[[spec.lifecycle.post_start]]
name = "health-check"
command = "curl -f http://localhost:8080/health"
failure_mode = "ignore"
run_mode = "blocking"
timeout = "60s"

[[spec.lifecycle.pre_stop]]
name = "drain-connections"
command = "curl -X POST http://localhost:8080/api/drain"
failure_mode = "ignore"
run_mode = "blocking"
timeout = "30s"

[[spec.lifecycle.post_stop]]
name = "cleanup-temp-files"
command = "rm -rf /tmp/app-*"
failure_mode = "ignore"
run_mode = "blocking"

[[spec.lifecycle.post_stop]]
name = "backup-logs"
command = "tar -czf /backups/app-logs-$(date +%Y%m%d).tar.gz /var/log/app/"
failure_mode = "ignore"
run_mode = "async"
```

### Job Lifecycle Hooks

Jobs accept the same `LifecycleHooks` structure through `JobSpec` in the Go
API or the JSON body sent to `POST /api/jobs`. Standalone `type = "job"`
configuration files are not supported.

### CronJob Lifecycle Hooks

CronJobs support two levels of lifecycle hooks:

1. **CronJob-level hooks**: Applied to every scheduled job execution
2. **JobTemplate hooks**: Defined in the job template

Hooks are merged when a job is created, with CronJob-level hooks taking precedence.

```toml
type = "cronjob"
[spec]
name = "daily-backup"
schedule = "0 2 * * *"
concurrency_policy = "Forbid"

[spec.lifecycle]
[[spec.lifecycle.pre_start]]
name = "check-maintenance-mode"
command = "curl -f http://maintenance-api/status"
failure_mode = "fail"
run_mode = "blocking"

[[spec.lifecycle.post_stop]]
name = "update-metrics"
command = "curl -X POST http://metrics-api/backup-completed"
failure_mode = "ignore"
run_mode = "async"

[spec.job_template]
name = "backup-job"
command = "bash /scripts/backup.sh"

[spec.job_template.lifecycle]
[[spec.job_template.lifecycle.pre_start]]
name = "check-disk-space"
command = "df -h | grep '/backup' | awk '{print $4}' | sed 's/%//' | awk '$1 < 90'"
failure_mode = "fail"
run_mode = "blocking"

[[spec.job_template.lifecycle.post_stop]]
name = "verify-backup"
command = "bash /scripts/verify-backup.sh"
failure_mode = "retry"
run_mode = "blocking"
```

### Programmatic Hook Configuration

```go
package main

import (
    "time"
    "github.com/loykin/provisr"
)

func main() {
    mgr := provisr.New()

    spec := provisr.Spec{
        Name:    "web-app",
        Command: "python app.py",
        Lifecycle: provisr.LifecycleHooks{
            PreStart: []provisr.Hook{
                {
                    Name:        "setup-env",
                    Command:     "source /app/setup.sh",
                    FailureMode: provisr.FailureModeFail,
                    RunMode:     provisr.RunModeBlocking,
                    Timeout:     30 * time.Second,
                },
            },
            PostStart: []provisr.Hook{
                {
                    Name:        "notify-started",
                    Command:     "curl -X POST http://notifications/app-started",
                    FailureMode: provisr.FailureModeIgnore,
                    RunMode:     provisr.RunModeAsync,
                },
            },
            PreStop: []provisr.Hook{
                {
                    Name:        "graceful-shutdown",
                    Command:     "curl -X POST http://localhost:8080/shutdown",
                    FailureMode: provisr.FailureModeIgnore,
                    RunMode:     provisr.RunModeBlocking,
                    Timeout:     15 * time.Second,
                },
            },
            PostStop: []provisr.Hook{
                {
                    Name:        "cleanup",
                    Command:     "rm -rf /tmp/app-cache",
                    FailureMode: provisr.FailureModeIgnore,
                    RunMode:     provisr.RunModeBlocking,
                },
            },
        },
    }

    if err := mgr.Register(spec); err != nil {
        panic(err)
    }

    if err := mgr.Start("web-app"); err != nil {
        panic(err)
    }
}
```

### Security Considerations

- **Working-directory validation**: Hook work directories reject `..` traversal
- **Environment isolation**: Hooks run with the same environment as the main process
- **Timeout enforcement**: All hooks have configurable timeouts to prevent hanging
- **Failure isolation**: Hook failures don't affect other hooks (except in fail mode)
- **Logging**: All hook executions are logged with detailed status information

## TLS Configuration

Provisr supports HTTPS with flexible TLS configuration options for secure communication.

### Server TLS Configuration

#### Option 1: Auto-generated Self-signed Certificates (Development)

```toml
[server]
listen = ":8443"
base_path = "/api"

[server.tls]
enabled = true
dir = "./tls"
auto_generate = true

[server.tls.auto_gen]
common_name = "localhost"
dns_names = ["localhost", "127.0.0.1", "provisr.local"]
ip_addresses = ["127.0.0.1"]
valid_days = 365
```

#### Option 2: Manual Certificate Files (Production)

```toml
[server]
listen = ":8443"

[server.tls]
enabled = true
cert_file = "/etc/ssl/certs/provisr.crt"
key_file = "/etc/ssl/private/provisr.key"
```

#### Option 3: Directory-based Certificates

```toml
[server.tls]
enabled = true
dir = "/etc/provisr/tls"
# Looks for tls.crt, tls.key, and tls_ca.crt in the directory
```

### Client TLS Configuration

```go
// Basic HTTPS client
config := client.DefaultTLSConfig()
c := client.New(config)

// Insecure client (skip verification - development only)
config := client.InsecureConfig()
c := client.New(config)

// Custom TLS client with CA certificate
config := client.Config{
    BaseURL: "https://provisr.example.com:8443/api",
    TLS: &client.TLSClientConfig{
        Enabled:    true,
        CACert:     "/path/to/ca.crt",
        ServerName: "provisr.example.com",
        SkipVerify: false,
    },
}
c := client.New(config)
```

### TLS Configuration Priority

1. **cert_file + key_file**: Explicit certificate files (highest priority)
2. **dir + auto_generate=true**: Auto-generate certificates in directory
3. **dir**: Use existing certificates from directory

### Security Notes

- **Development**: Use `auto_generate = true` for quick setup with self-signed certificates
- **Production**: Always use certificates from a trusted CA
- **File Permissions**: Ensure private keys have restrictive permissions (0600)
- **TLS Versions**: Supports TLS 1.2 and 1.3 (1.3 is default)

## Embedding

Embed provisr into existing Gin or Echo applications:

```go
import "github.com/loykin/provisr"

mgr := provisr.New()

// Basic integration - register all endpoints under a Gin router group
endpoints := provisr.NewAPIEndpoints(mgr, "/api")
endpoints.RegisterAll(r.Group("/api"))

// Individual endpoints with custom middleware
apiGroup := r.Group("/api")
apiGroup.GET("/status", loggingMiddleware(), endpoints.StatusHandler())
apiGroup.POST("/start", authMiddleware(), endpoints.StartHandler())

// Or mount as a plain net/http handler (works with Echo, stdlib mux, etc.)
router := provisr.NewRouter(mgr, "/api")
http.Handle("/api/", router.Handler())
```

### Output Streaming

Capture process stdout/stderr at runtime without polling log files:

```go
pr, pw := io.Pipe()

mgr.Register(provisr.Spec{
    Name:    "notebook",
    Command: "jupyter notebook --no-browser",
    Log: provisr.LogConfig{
        File: provisr.LogFileConfig{
            StdoutWriter: pw,
        },
    },
})

// Read output in a goroutine
go io.Copy(os.Stdout, pr)
```

See `examples/embedded_http_gin` and `examples/embedded_http_echo` for complete examples.

## Metrics

Prometheus metrics for processes, jobs, and cronjobs:

```go
// Enable metrics
provisr.RegisterMetricsDefault()

// Serve metrics endpoint
go provisr.ServeMetrics(":9090")
```

Available metrics: process starts/stops/restarts, job completions, cronjob schedules. See `examples/embedded_metrics` for details.

## Examples

### Framework Integration
- `embedded_http_gin` / `embedded_http_echo` - Embed API into web frameworks
- `embedded_client` - Client/daemon interaction patterns

### Process Management
- `embedded` - Basic embedding and process management
- `embedded_process_group` - Process group operations
- `programs_directory` - Directory-based configuration

### Jobs and Scheduling
- `job_basic` / `job_advanced` - One-time job execution
- `cronjob_basic` - Scheduled recurring jobs

### Advanced Features
- `embedded_lifecycle_hooks` - Lifecycle hook patterns
- `embedded_metrics` - Prometheus metrics integration
- `embedded_logger` - Custom logging setup

### Storage & Authentication
- `auth_basic` - Authentication system usage and API examples
- `auth_login` - CLI login and session management examples

See the `examples/` directory for complete implementations.

## File Locations

- **PID files**: Written while a process runs and removed when it ends. Defaults to `<pid_dir>/<name>.pid`
- **Logs**: Written to `<log.dir>/<name>.stdout.log` and `<log.dir>/<name>.stderr.log`
- **Config**: Main config typically `config/config.toml`, programs directory for individual process files

Paths must be absolute when using HTTP API. File rotation is handled automatically with configurable limits.

## Security

- Input validation prevents path traversal attacks
- PID reuse protection using process start time verification
- Run with least privileges and restrict file system access

## License

MIT
