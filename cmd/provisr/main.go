package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/loykin/provisr"
	historyruntime "github.com/loykin/provisr/internal/history"
	"github.com/loykin/provisr/internal/history/clickhouse"
	"github.com/loykin/provisr/internal/history/opensearch"
	"github.com/spf13/cobra"
)

func main() {
	mgr := provisr.New()
	root, bind := buildRoot(mgr)
	// set up metrics hook
	bind()

	if err := root.Execute(); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// GlobalFlags holds minimal global/persistent flags for CLI commands
type GlobalFlags struct {
	ConfigPath string // Only config path for CLI commands
}

// ProcessFlags holds process-related flags
type ProcessFlags struct {
	Name            string
	CmdStr          string
	Retries         uint32
	RetryInterval   time.Duration
	AutoRestart     bool
	RestartInterval time.Duration
	StartDuration   time.Duration
	Instances       int
	// API connection
	APIUrl     string
	APITimeout time.Duration
}

// RegisterFlags holds flags for register command
type RegisterFlags struct {
	Name       string
	Command    string
	WorkDir    string
	LogDir     string
	AutoStart  bool
	APIUrl     string
	APITimeout time.Duration
}

// RegisterFileFlags holds flags for register-file command
type RegisterFileFlags struct {
	FilePath   string
	APIUrl     string
	APITimeout time.Duration
}

// UnregisterFlags holds flags for unregister command
type UnregisterFlags struct {
	Name       string
	APIUrl     string
	APITimeout time.Duration
}

// GroupCommandFlags holds group-related flags
type GroupCommandFlags struct {
	GroupName  string
	APIUrl     string
	APITimeout time.Duration
}

// buildRoot creates the root command with improved structure
func buildRoot(mgr *provisr.Manager) (*cobra.Command, func()) {
	globalFlags := &GlobalFlags{}
	processFlags := &ProcessFlags{}
	registerFlags := &RegisterFlags{}
	registerFileFlags := &RegisterFileFlags{}
	unregisterFlags := &UnregisterFlags{}
	groupFlags := &GroupCommandFlags{}
	cronFlags := &CronFlags{}
	templateFlags := &TemplateCreateFlags{}

	provisrCommand := command{mgr: mgr}

	root := createRootCommand(globalFlags)

	// Add subcommands
	root.AddCommand(
		createRegisterCommand(provisrCommand, registerFlags, globalFlags),
		createRegisterFileCommand(provisrCommand, registerFileFlags, globalFlags),
		createUnregisterCommand(provisrCommand, unregisterFlags, globalFlags),
		createStartCommand(provisrCommand, processFlags),
		createStatusCommand(provisrCommand, processFlags),
		createStopCommand(provisrCommand, processFlags),
		createCronCommand(provisrCommand, cronFlags),
		createGroupStartCommand(provisrCommand, groupFlags),
		createGroupStopCommand(provisrCommand, groupFlags),
		createGroupStatusCommand(provisrCommand, groupFlags),
		createAuthCommand(provisrCommand, globalFlags),
		createLoginCommand(provisrCommand),
		createLogoutCommand(provisrCommand),
		createServeCommand(globalFlags),
		createTemplateCommand(provisrCommand, templateFlags),
	)

	return root, func() {
		// No complex pre-run setup needed for simplified CLI
	}
}

// createRootCommand creates the root command with minimal persistent flags
func createRootCommand(flags *GlobalFlags) *cobra.Command {
	root := &cobra.Command{
		Use:   "provisr",
		Short: "Process management and supervision tool",
		Long: `Provisr is a lightweight process manager for starting, stopping, 
and monitoring processes locally or via remote daemon connection.

Examples:
	provisr register --name=myapp --command="python app.py"
	provisr start --name=myapp
  provisr status --name=myapp
  provisr serve                     # Start daemon
  provisr status --api-url=http://remote:8080/api  # Remote status`,
	}

	// Only essential flags for CLI commands
	root.PersistentFlags().StringVar(&flags.ConfigPath, "config", "", "path to TOML config file (optional)")

	return root
}

// createRegisterCommand creates the register subcommand
func createRegisterCommand(provisrCommand command, registerFlags *RegisterFlags, globalFlags *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "register",
		Short: "Register a new process",
		Long: `Register a new process by creating a program file in the programs directory.
This allows the process to be managed by the provisr daemon.

Examples:
  provisr register --name=web --command="python app.py" --work-dir=/app
  provisr register --name=api --command="./api-server" --log-dir=/var/log/api --auto-start`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return provisrCommand.Register(RegisterFlags{
				Name:       registerFlags.Name,
				Command:    registerFlags.Command,
				WorkDir:    registerFlags.WorkDir,
				LogDir:     registerFlags.LogDir,
				AutoStart:  registerFlags.AutoStart,
				APIUrl:     registerFlags.APIUrl,
				APITimeout: registerFlags.APITimeout,
			}, globalFlags.ConfigPath)
		},
	}

	// Add flags specific to register command
	cmd.Flags().StringVar(&registerFlags.Name, "name", "", "process name (required)")
	cmd.Flags().StringVar(&registerFlags.Command, "command", "", "command to run (required)")
	cmd.Flags().StringVar(&registerFlags.WorkDir, "work-dir", "", "working directory")
	cmd.Flags().StringVar(&registerFlags.LogDir, "log-dir", "", "log directory")
	cmd.Flags().BoolVar(&registerFlags.AutoStart, "auto-start", false, "auto-start process when daemon starts")

	// Remote daemon connection
	cmd.Flags().StringVar(&registerFlags.APIUrl, "api-url", "", "remote daemon URL (e.g. http://host:8080/api)")
	cmd.Flags().DurationVar(&registerFlags.APITimeout, "api-timeout", 10*time.Second, "request timeout")

	// Mark required flags
	if err := cmd.MarkFlagRequired("name"); err != nil {
		panic(err)
	}
	if err := cmd.MarkFlagRequired("command"); err != nil {
		panic(err)
	}

	return cmd
}

// createRegisterFileCommand creates the register-file subcommand
func createRegisterFileCommand(provisrCommand command, registerFileFlags *RegisterFileFlags, globalFlags *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "register-file",
		Short: "Register a process from JSON file",
		Long: `Register a process by copying an existing JSON file to the programs directory.
The JSON file must contain valid process configuration.

Examples:
  provisr register-file --file=./my-process.json
  provisr register-file --file=./web-server.json --api-url=http://remote:8080/api

JSON file format example:
{
  "name": "web-server",
  "command": "python app.py",
  "work_dir": "/app",
  "auto_restart": true,
  "log": {
    "file": {
      "dir": "/var/log"
    }
  }
}`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return provisrCommand.RegisterFile(RegisterFileFlags{
				FilePath:   registerFileFlags.FilePath,
				APIUrl:     registerFileFlags.APIUrl,
				APITimeout: registerFileFlags.APITimeout,
			}, globalFlags.ConfigPath)
		},
	}

	// Add flags specific to register-file command
	cmd.Flags().StringVar(&registerFileFlags.FilePath, "file", "", "path to JSON file (required)")

	// Remote daemon connection
	cmd.Flags().StringVar(&registerFileFlags.APIUrl, "api-url", "", "remote daemon URL (e.g. http://host:8080/api)")
	cmd.Flags().DurationVar(&registerFileFlags.APITimeout, "api-timeout", 10*time.Second, "request timeout")

	// Mark required flags
	if err := cmd.MarkFlagRequired("file"); err != nil {
		panic(err)
	}

	return cmd
}

// createUnregisterCommand creates the unregister subcommand
func createUnregisterCommand(provisrCommand command, unregisterFlags *UnregisterFlags, globalFlags *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "unregister",
		Short: "Unregister a process",
		Long: `Unregister a process by removing its program file from the programs directory.
This prevents the process from being managed by the provisr daemon.
Processes defined in config.toml cannot be unregistered.

Examples:
  provisr unregister --name=web
  provisr unregister --name=api --api-url=http://remote:8080/api`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return provisrCommand.Unregister(UnregisterFlags{
				Name:       unregisterFlags.Name,
				APIUrl:     unregisterFlags.APIUrl,
				APITimeout: unregisterFlags.APITimeout,
			}, globalFlags.ConfigPath)
		},
	}

	// Add flags specific to unregister command
	cmd.Flags().StringVar(&unregisterFlags.Name, "name", "", "process name (required)")

	// Remote daemon connection
	cmd.Flags().StringVar(&unregisterFlags.APIUrl, "api-url", "", "remote daemon URL (e.g. http://host:8080/api)")
	cmd.Flags().DurationVar(&unregisterFlags.APITimeout, "api-timeout", 10*time.Second, "request timeout")

	// Mark required flags
	if err := cmd.MarkFlagRequired("name"); err != nil {
		panic(err)
	}

	return cmd
}

// createStartCommand creates the start subcommand
func createStartCommand(provisrCommand command, processFlags *ProcessFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "start",
		Short: "Start a process",
		Long: `Start a registered process with the specified name.
Processes must be registered first via config file and daemon.

Examples:
  provisr start --name=web
  provisr start --name=api`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return provisrCommand.Start(StartFlags{
				Name:       processFlags.Name,
				APIUrl:     processFlags.APIUrl,
				APITimeout: processFlags.APITimeout,
			})
		},
	}

	// Add flags specific to start command
	cmd.Flags().StringVar(&processFlags.Name, "name", "", "process name (required)")

	// Remote daemon connection
	cmd.Flags().StringVar(&processFlags.APIUrl, "api-url", "", "remote daemon URL (e.g. http://host:8080/api)")
	cmd.Flags().DurationVar(&processFlags.APITimeout, "api-timeout", 10*time.Second, "request timeout")

	// Mark required flags
	if err := cmd.MarkFlagRequired("name"); err != nil {
		panic(err) // This should never happen during setup
	}

	return cmd
}

// createStatusCommand creates the status subcommand
func createStatusCommand(provisrCommand command, processFlags *ProcessFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show process status",
		Long: `Show the status of processes managed by provisr.

Examples:
  provisr status                    # Show all processes
  provisr status --name=web         # Show specific process
  provisr status --api-url=http://remote:8080/api  # Remote status`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return provisrCommand.Status(StatusFlags{
				Name:       processFlags.Name,
				APIUrl:     processFlags.APIUrl,
				APITimeout: processFlags.APITimeout,
				Detailed:   cmd.Flag("detailed").Changed,
			})
		},
	}
	cmd.Flags().StringVar(&processFlags.Name, "name", "", "process name (optional)")
	cmd.Flags().StringVar(&processFlags.APIUrl, "api-url", "", "remote daemon URL (e.g. http://host:8080/api)")
	cmd.Flags().DurationVar(&processFlags.APITimeout, "api-timeout", 30*time.Second, "request timeout")
	cmd.Flags().Bool("detailed", false, "show detailed info")
	return cmd
}

// createStopCommand creates the stop subcommand
func createStopCommand(provisrCommand command, processFlags *ProcessFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "stop",
		Short: "Stop a process",
		Long: `Stop processes managed by provisr.

Examples:
  provisr stop --name=web           # Stop specific process
  provisr stop --name=web --wait=5s # Stop with custom wait time
  provisr stop --api-url=http://remote:8080/api  # Remote stop`,
		RunE: func(cmd *cobra.Command, args []string) error {
			var waitDuration time.Duration
			if cmd.Flag("wait").Changed {
				waitDuration, _ = cmd.Flags().GetDuration("wait")
			} else {
				waitDuration = 3 * time.Second
			}
			return provisrCommand.Stop(StopFlags{
				Name:       processFlags.Name,
				APIUrl:     processFlags.APIUrl,
				APITimeout: processFlags.APITimeout,
				Wait:       waitDuration,
			})
		},
	}
	cmd.Flags().StringVar(&processFlags.Name, "name", "", "process name (required)")
	cmd.Flags().Duration("wait", 3*time.Second, "time to wait for graceful shutdown")
	cmd.Flags().StringVar(&processFlags.APIUrl, "api-url", "", "remote daemon URL (e.g. http://host:8080/api)")
	cmd.Flags().DurationVar(&processFlags.APITimeout, "api-timeout", 30*time.Second, "request timeout")

	// Mark required flags
	if err := cmd.MarkFlagRequired("name"); err != nil {
		panic(err) // This should never happen during setup
	}
	return cmd
}

// createCronCommand creates the cron subcommand
func createCronCommand(provisrCommand command, cronFlags *CronFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cron",
		Short: "Control scheduled jobs via daemon (REST)",
		Long: `Cron jobs are executed by the provisr daemon started with 'serve'.
This command communicates with the running daemon via REST to verify readiness.

Examples:
  provisr cron                 # Verify daemon is running and has loaded cron jobs
  provisr cron --api-url=http://remote:8080/api`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return provisrCommand.Cron(CronFlags{
				APIUrl:      cronFlags.APIUrl,
				APITimeout:  cronFlags.APITimeout,
				NonBlocking: true, // CLI should not block; daemon runs scheduler
			})
		},
	}
	cmd.Flags().StringVar(&cronFlags.APIUrl, "api-url", "", "remote daemon URL (e.g. http://host:8080/api)")
	cmd.Flags().DurationVar(&cronFlags.APITimeout, "api-timeout", 30*time.Second, "request timeout")
	return cmd
}

// createGroupStartCommand creates the group-start subcommand
func createGroupStartCommand(provisrCommand command, groupFlags *GroupCommandFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "group-start",
		Short: "Start a process group",
		Long: `Start all processes in a named group.

Example:
  provisr group-start --group=webstack
  provisr group-start --group=webstack --api-url=http://127.0.0.1:8080/api`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return provisrCommand.GroupStart(GroupFlags{
				GroupName:  groupFlags.GroupName,
				APIUrl:     groupFlags.APIUrl,
				APITimeout: groupFlags.APITimeout,
			})
		},
	}
	cmd.Flags().StringVar(&groupFlags.GroupName, "group", "", "group name (required)")
	cmd.Flags().StringVar(&groupFlags.APIUrl, "api-url", "", "remote daemon URL (e.g. http://host:8080/api)")
	cmd.Flags().DurationVar(&groupFlags.APITimeout, "api-timeout", 30*time.Second, "request timeout")

	// Mark required flags
	if err := cmd.MarkFlagRequired("group"); err != nil {
		panic(err) // This should never happen during setup
	}
	return cmd
}

// createGroupStopCommand creates the group-stop subcommand
func createGroupStopCommand(provisrCommand command, groupFlags *GroupCommandFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "group-stop",
		Short: "Stop a process group",
		Long: `Stop all processes in a named group.

Example:
  provisr group-stop --group=webstack
  provisr group-stop --group=webstack --wait=5s
  provisr group-stop --group=webstack --api-url=http://127.0.0.1:8080/api`,
		RunE: func(cmd *cobra.Command, args []string) error {
			var waitDuration time.Duration
			if cmd.Flag("wait").Changed {
				waitDuration, _ = cmd.Flags().GetDuration("wait")
			} else {
				waitDuration = 3 * time.Second
			}
			return provisrCommand.GroupStop(GroupFlags{
				GroupName:  groupFlags.GroupName,
				APIUrl:     groupFlags.APIUrl,
				APITimeout: groupFlags.APITimeout,
				Wait:       waitDuration,
			})
		},
	}
	cmd.Flags().StringVar(&groupFlags.GroupName, "group", "", "group name (required)")
	cmd.Flags().Duration("wait", 3*time.Second, "time to wait for graceful shutdown")
	cmd.Flags().StringVar(&groupFlags.APIUrl, "api-url", "", "remote daemon URL (e.g. http://host:8080/api)")
	cmd.Flags().DurationVar(&groupFlags.APITimeout, "api-timeout", 30*time.Second, "request timeout")

	// Mark required flags
	if err := cmd.MarkFlagRequired("group"); err != nil {
		panic(err) // This should never happen during setup
	}
	return cmd
}

// createGroupStatusCommand creates the group-status subcommand
func createGroupStatusCommand(provisrCommand command, groupFlags *GroupCommandFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "group-status",
		Short: "Show group status",
		Long: `Show status of all processes in a named group.

Example:
  provisr group-status --group=webstack
  provisr group-status --group=webstack --api-url=http://127.0.0.1:8080/api`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return provisrCommand.GroupStatus(GroupFlags{
				GroupName:  groupFlags.GroupName,
				APIUrl:     groupFlags.APIUrl,
				APITimeout: groupFlags.APITimeout,
			})
		},
	}
	cmd.Flags().StringVar(&groupFlags.GroupName, "group", "", "group name (required)")
	cmd.Flags().StringVar(&groupFlags.APIUrl, "api-url", "", "remote daemon URL (e.g. http://host:8080/api)")
	cmd.Flags().DurationVar(&groupFlags.APITimeout, "api-timeout", 30*time.Second, "request timeout")

	// Mark required flags
	if err := cmd.MarkFlagRequired("group"); err != nil {
		panic(err) // This should never happen during setup
	}
	return cmd
}

// createServeCommand creates the serve subcommand
func createServeCommand(globalFlags *GlobalFlags) *cobra.Command {
	serveFlags := &ServeFlags{
		ConfigPath: globalFlags.ConfigPath,
	}

	cmd := &cobra.Command{
		Use:   "serve [config.toml]",
		Short: "Start the provisr daemon",
		Long: `Start the provisr daemon server to manage processes.
All configuration is loaded from config.toml file.

Examples:
  provisr serve                     # Start daemon (uses --config)
  provisr serve config.toml         # Start with specific config file
  provisr serve --daemonize         # Run as daemon in background (configured via [daemon])`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSimpleServeCommand(serveFlags, args)
		},
	}

	// Add daemonize flags
	cmd.Flags().BoolVar(&serveFlags.Daemonize, "daemonize", false, "run as daemon in background")
	cmd.Flags().StringVar(&serveFlags.LogFile, "logfile", "", "redirect daemon logs to file")

	return cmd
}

func runSimpleServeCommand(flags *ServeFlags, args []string) (err error) {
	configPath := flags.ConfigPath
	if len(args) > 0 {
		configPath = args[0]
	}

	if configPath == "" {
		return fmt.Errorf("config file required for serve command. Use --config=config.toml or provide as argument")
	}

	// Load unified config once
	cfg, err := provisr.LoadConfig(configPath)
	if err != nil {
		return fmt.Errorf("error loading config: %w", err)
	}

	// Enforce that pid_dir is configured and usable for PID file creation
	if cfg.PIDDir == "" {
		return fmt.Errorf("pid_dir must be set in the config to determine where to write process PID files")
	}
	pidDir := cfg.PIDDir
	if !filepath.IsAbs(pidDir) {
		pidDir = filepath.Join(filepath.Dir(configPath), pidDir)
	}
	if err := os.MkdirAll(pidDir, 0o750); err != nil {
		return fmt.Errorf("failed to create pid_dir %s: %w", pidDir, err)
	}

	// Daemon process settings are separate from the HTTP server settings.
	if flags.Daemonize {
		pidfile := ""
		logfile := flags.LogFile
		if cfg.Daemon != nil {
			pidfile = cfg.Daemon.PIDFile
			if logfile == "" {
				logfile = cfg.Daemon.LogFile
			}
		}
		return daemonize(pidfile, logfile)
	}

	// Whatever makes this function return, the deferred calls take down what there
	// is by then, from the outside in: the server, cron jobs, jobs, processes, and
	// at last the history stores, which record how the processes ended.
	var historyClosers []io.Closer
	defer func() {
		for _, closer := range historyClosers {
			_ = closer.Close()
		}
	}()

	// Create manager (PID-only management; persistent store removed)
	mgr := provisr.New()
	defer func() { err = errors.Join(err, mgr.Shutdown()) }()

	// Apply global environment
	mgr.SetGlobalEnv(cfg.GlobalEnv)

	// Convert and set group definitions
	managerGroups := make([]provisr.ManagerInstanceGroup, len(cfg.GroupSpecs))
	for i, group := range cfg.GroupSpecs {
		managerGroups[i] = provisr.ManagerInstanceGroup{
			Name:    group.Name,
			Members: group.Members,
		}
	}
	mgr.SetInstanceGroups(managerGroups)
	var historyReader provisr.HistoryReader
	retentionCtx, stopRetention := context.WithCancel(context.Background())
	defer stopRetention()

	// Every configured history backend is a store. Events fan out to all
	// enabled stores; primary selects the store used by the HTTP read API.
	if cfg.History != nil && cfg.History.Enabled {
		var sinks []provisr.HistorySink
		register := func(name string, sink provisr.HistorySink, retention, interval time.Duration) error {
			sinks = append(sinks, sink)
			if closer, ok := sink.(io.Closer); ok {
				historyClosers = append(historyClosers, closer)
			}
			if name == cfg.History.Primary {
				reader, ok := sink.(provisr.HistoryReader)
				if !ok {
					return fmt.Errorf("history primary store %q does not support reading", name)
				}
				historyReader = reader
			}
			if retention > 0 {
				pruner, ok := sink.(provisr.HistoryPruner)
				if !ok {
					return fmt.Errorf("history store %q does not support retention", name)
				}
				go historyruntime.StartRetention(retentionCtx, pruner, retention, interval, nil,
					func(deleted int64, err error) {
						if err != nil {
							fmt.Printf("Warning: failed to clean %s history: %v\n", name, err)
						} else if deleted > 0 {
							fmt.Printf("Cleaned %d expired %s history row(s)\n", deleted, name)
						}
					})
			}
			return nil
		}

		if store := cfg.History.Stores.SQLite; store != nil && store.Enabled {
			migrate := store.Migrate == nil || *store.Migrate
			dsn := store.DSN
			if dsn == "" {
				dsn = "provisr-history.db"
			}
			sink, err := provisr.NewSinkFromDSNWithOptions(dsn, provisr.HistorySinkOptions{Migrate: migrate})
			if err != nil {
				return fmt.Errorf("setup sqlite history store: %w", err)
			}
			if err := register("sqlite", sink, store.Retention, store.CleanupInterval); err != nil {
				return err
			}
		}
		if store := cfg.History.Stores.Postgres; store != nil && store.Enabled {
			migrate := store.Migrate == nil || *store.Migrate
			sink, err := provisr.NewSinkFromDSNWithOptions(store.DSN, provisr.HistorySinkOptions{Migrate: migrate})
			if err != nil {
				return fmt.Errorf("setup postgres history store: %w", err)
			}
			if err := register("postgres", sink, store.Retention, store.CleanupInterval); err != nil {
				return err
			}
		}
		if store := cfg.History.Stores.ClickHouse; store != nil && store.Enabled {
			migrate := store.Migrate == nil || *store.Migrate
			table := store.Table
			if table == "" {
				table = "process_history"
			}
			sink, err := clickhouse.NewWithOptions(store.DSN, table, clickhouse.Options{Migrate: migrate})
			if err != nil {
				return fmt.Errorf("setup clickhouse history store: %w", err)
			}
			if err := register("clickhouse", sink, store.Retention, store.CleanupInterval); err != nil {
				return err
			}
		}
		if store := cfg.History.Stores.OpenSearch; store != nil && store.Enabled {
			migrate := store.Migrate == nil || *store.Migrate
			sink, err := opensearch.NewWithOptions(store.URL, store.Index, opensearch.Options{Migrate: migrate})
			if err != nil {
				return fmt.Errorf("setup opensearch history store: %w", err)
			}
			if err := register("opensearch", sink, store.Retention, store.CleanupInterval); err != nil {
				return err
			}
		}

		if len(sinks) > 0 {
			mgr.SetHistorySinks(sinks...)
			fmt.Printf("History tracking enabled (%d store(s))\n", len(sinks))
		}
		if cfg.History.Primary != "" && historyReader == nil {
			return fmt.Errorf("history primary store %q is not enabled", cfg.History.Primary)
		}
	}

	// Setup metrics from config
	if cfg.Metrics != nil && cfg.Metrics.Enabled {
		mgr.SetObservers(provisr.MetricsObserver())
		// Configure process metrics if enabled
		if cfg.Metrics.ProcessMetrics != nil && cfg.Metrics.ProcessMetrics.Enabled {
			processMetricsConfig := *cfg.Metrics.ProcessMetrics

			// Register metrics with process metrics support
			if err := provisr.RegisterMetricsWithProcessMetricsDefault(processMetricsConfig); err != nil {
				fmt.Printf("Warning: failed to register process metrics: %v\n", err)
			}

			// Create and configure process metrics collector
			collector := provisr.NewProcessMetricsCollector(processMetricsConfig)
			if err := mgr.SetProcessMetricsCollector(collector); err != nil {
				fmt.Printf("Warning: failed to setup process metrics collector: %v\n", err)
			} else {
				fmt.Printf("Started process metrics collection (interval: %v, history: %d)\n",
					processMetricsConfig.Interval,
					processMetricsConfig.MaxHistory)
			}
		} else {
			// Register standard metrics only
			if err := provisr.RegisterMetricsDefault(); err != nil {
				fmt.Printf("Warning: failed to register metrics: %v\n", err)
			}
		}

		if cfg.Metrics.Listen != "" {
			go func() {
				if err := provisr.ServeMetrics(cfg.Metrics.Listen); err != nil {
					fmt.Printf("Metrics server error: %v\n", err)
				}
			}()
		}
	}

	// Check Server config (was HTTP config)
	if cfg.Server == nil {
		return fmt.Errorf("server must be configured to run serve command")
	}

	jobManager := provisr.NewJobManager(mgr)
	defer func() { _ = jobManager.Shutdown() }()

	// Always create the cron scheduler (even with zero initial jobs) so the
	// HTTP /cronjobs* endpoints can register jobs on a running daemon, not
	// just at startup from config.
	cronScheduler := provisr.NewCronScheduler(jobManager)
	defer func() { _ = cronScheduler.Stop() }()

	// The port comes before the processes: if another provisr has it, that one may
	// have the processes as well.
	server, err := provisr.Listen(*cfg.Server, mgr, cronScheduler, historyReader, cfg.ResolvedProgramsDirectory)
	if err != nil {
		return fmt.Errorf("failed to create server: %w", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err = errors.Join(err, server.Shutdown(ctx))
	}()

	// From here on there are processes to clean up. Another signal does not cut
	// that short.
	terminated := make(chan os.Signal, 1)
	signal.Notify(terminated, syscall.SIGINT, syscall.SIGTERM)

	// Apply config: recover from PID files, start missing, and cleanup removed processes
	applied := make(chan error, 1)
	go func() { applied <- mgr.ApplyConfig(cfg.Specs) }()
	select {
	case err := <-applied:
		if err != nil {
			fmt.Printf("Warning: failed to apply config: %v\n", err)
		}
	case <-terminated:
		fmt.Println("Shutting down during startup...")
		err := mgr.Shutdown() // makes ApplyConfig return
		<-applied
		return err
	}

	for _, j := range cfg.CronJobs {
		if err := cronScheduler.Add(j); err != nil {
			return fmt.Errorf("failed to add cron job %s: %w", j.Name, err)
		}
	}
	if len(cfg.CronJobs) > 0 {
		fmt.Printf("Started cron scheduler with %d job(s)\n", len(cfg.CronJobs))
	}

	protocol := "HTTP"
	if server.TLSConfig != nil {
		protocol = "HTTPS"
	}
	server.Start()
	fmt.Printf("Starting provisr %s server on %s%s\n", protocol, cfg.Server.Listen, cfg.Server.BasePath)

	<-terminated
	fmt.Println("Shutting down...")
	return nil
}

// createAuthCommand creates the auth command with subcommands
func createAuthCommand(provisrCommand command, globalFlags *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Authentication management commands",
		Long: `Manage users for authentication.

Examples:
  provisr auth user create --username=admin --password=secret --roles=admin
  provisr auth user list`,
	}

	// Add subcommands
	cmd.AddCommand(
		createAuthUserCommand(provisrCommand, globalFlags),
		createAuthTestCommand(provisrCommand, globalFlags),
	)

	return cmd
}

// createAuthUserCommand creates the auth user subcommand
func createAuthUserCommand(provisrCommand command, globalFlags *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "user",
		Short: "User management commands",
		Long:  "Manage user accounts for authentication",
	}

	// Add user subcommands
	cmd.AddCommand(
		createAuthUserCreateCommand(provisrCommand, globalFlags),
		createAuthUserListCommand(provisrCommand, globalFlags),
		createAuthUserDeleteCommand(provisrCommand, globalFlags),
		createAuthUserPasswordCommand(provisrCommand, globalFlags),
	)

	return cmd
}

// createAuthUserCreateCommand creates the auth user create subcommand
func createAuthUserCreateCommand(provisrCommand command, globalFlags *GlobalFlags) *cobra.Command {
	flags := &AuthUserCreateFlags{}

	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a new user",
		Long: `Create a new user account for authentication.

Examples:
  provisr auth user create --username=admin --password=secret --roles=admin
  provisr auth user create --username=operator --password=secret --email=op@example.com --roles=operator`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return provisrCommand.AuthUserCreate(*flags, globalFlags.ConfigPath)
		},
	}

	cmd.Flags().StringVar(&flags.Username, "username", "", "username (required)")
	cmd.Flags().StringVar(&flags.Password, "password", "", "password (required)")
	cmd.Flags().StringVar(&flags.Email, "email", "", "email address")
	cmd.Flags().StringSliceVar(&flags.Roles, "roles", nil, "user roles: admin, operator, or viewer (required, comma-separated)")

	_ = cmd.MarkFlagRequired("username")
	_ = cmd.MarkFlagRequired("password")
	_ = cmd.MarkFlagRequired("roles")

	return cmd
}

// createAuthUserListCommand creates the auth user list subcommand
func createAuthUserListCommand(provisrCommand command, globalFlags *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List all users",
		Long:  "List all user accounts in the system",
		RunE: func(cmd *cobra.Command, args []string) error {
			return provisrCommand.AuthUserList(globalFlags.ConfigPath)
		},
	}

	return cmd
}

// createAuthUserDeleteCommand creates the auth user delete subcommand
func createAuthUserDeleteCommand(provisrCommand command, globalFlags *GlobalFlags) *cobra.Command {
	flags := &AuthUserDeleteFlags{}

	cmd := &cobra.Command{
		Use:   "delete",
		Short: "Delete a user",
		Long: `Delete a user account from the system.

Examples:
  provisr auth user delete --username=olduser`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return provisrCommand.AuthUserDelete(*flags, globalFlags.ConfigPath)
		},
	}

	cmd.Flags().StringVar(&flags.Username, "username", "", "username to delete (required)")
	_ = cmd.MarkFlagRequired("username")

	return cmd
}

// createAuthUserPasswordCommand creates the auth user password subcommand
func createAuthUserPasswordCommand(provisrCommand command, globalFlags *GlobalFlags) *cobra.Command {
	flags := &AuthUserPasswordFlags{}

	cmd := &cobra.Command{
		Use:   "password",
		Short: "Reset user password",
		Long: `Reset a user's password.

Examples:
  provisr auth user password --username=admin --new-password=newsecret`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return provisrCommand.AuthUserPassword(*flags, globalFlags.ConfigPath)
		},
	}

	cmd.Flags().StringVar(&flags.Username, "username", "", "username (required)")
	cmd.Flags().StringVar(&flags.NewPassword, "new-password", "", "new password (required)")

	_ = cmd.MarkFlagRequired("username")
	_ = cmd.MarkFlagRequired("new-password")

	return cmd
}

// createAuthTestCommand creates the auth test subcommand
func createAuthTestCommand(provisrCommand command, globalFlags *GlobalFlags) *cobra.Command {
	flags := &AuthTestFlags{}

	cmd := &cobra.Command{
		Use:   "test",
		Short: "Test authentication with credentials",
		Long: `Test authentication with different methods and credentials.

Examples:
  provisr auth test --method=basic --username=admin --password=secret`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return provisrCommand.AuthTest(*flags, globalFlags.ConfigPath)
		},
	}

	cmd.Flags().StringVar(&flags.Method, "method", "basic", "authentication method (basic, jwt)")
	cmd.Flags().StringVar(&flags.Username, "username", "", "username (for basic auth)")
	cmd.Flags().StringVar(&flags.Password, "password", "", "password (for basic auth)")
	cmd.Flags().StringVar(&flags.Token, "token", "", "JWT token (for jwt auth)")

	return cmd
}

// createLoginCommand creates the login command
func createLoginCommand(provisrCommand command) *cobra.Command {
	flags := &LoginFlags{}

	cmd := &cobra.Command{
		Use:   "login",
		Short: "Login to provisr server",
		Long: `Login to provisr server and save session for future commands.

Examples:
  provisr login --username=admin --password=secret
  provisr login --server-url=http://remote:8080/api --username=admin --password=secret`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return provisrCommand.Login(*flags)
		},
	}

	cmd.Flags().StringVar(&flags.Method, "method", "basic", "authentication method (basic)")
	cmd.Flags().StringVar(&flags.Username, "username", "", "username (for basic auth)")
	cmd.Flags().StringVar(&flags.Password, "password", "", "password (for basic auth)")
	cmd.Flags().StringVar(&flags.ServerURL, "server-url", "", "server URL (default: http://localhost:8080/api)")

	return cmd
}

// createLogoutCommand creates the logout command
func createLogoutCommand(provisrCommand command) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "logout",
		Short: "Logout from provisr server",
		Long: `Logout from provisr server and clear saved session.

Examples:
  provisr logout`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return provisrCommand.Logout()
		},
	}

	return cmd
}

// createTemplateCommand creates the template command
func createTemplateCommand(provisrCommand command, templateFlags *TemplateCreateFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "template",
		Short: "Create process templates",
		Long: `Create process configuration templates for common service types.
Templates can be modified and registered using register-file command.

Supported template types:
  web       - Web application server
  api       - REST API service
  worker    - Background worker
  database  - Database service
  cron      - Scheduled task
  simple    - Basic process

Examples:
  provisr template --type=web --name=my-webapp
  provisr template --type=api --name=user-service
  provisr template --type=worker --output=./custom-worker.json
  provisr template --type=simple --name=hello-world --force`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return provisrCommand.TemplateCreate(TemplateCreateFlags{
				Name:   templateFlags.Name,
				Type:   templateFlags.Type,
				Force:  templateFlags.Force,
				Output: templateFlags.Output,
			})
		},
	}

	// Add flags specific to template command
	cmd.Flags().StringVar(&templateFlags.Type, "type", "", "template type (required): web, api, worker, database, cron, simple")
	cmd.Flags().StringVar(&templateFlags.Name, "name", "", "process name for template (defaults to type-sample)")
	cmd.Flags().StringVar(&templateFlags.Output, "output", "", "output file path (defaults to templates/name.json)")
	cmd.Flags().BoolVar(&templateFlags.Force, "force", false, "overwrite existing template file")

	// Mark required flags
	if err := cmd.MarkFlagRequired("type"); err != nil {
		panic(err)
	}

	return cmd
}
