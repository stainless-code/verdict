// Package serve is the `serve` verb's transport adapter: one loopback HTTP
// surface over the query layer the CLI verbs share. It serves local writes
// unless --read-only, the one write-posture knob shared with mcp and lsp.
package serve

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/query"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/posture"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	defaultHost       = loopbackV4
	defaultCheck      = "critical"
	readHeaderTimeout = 5 * time.Second
	readTimeout       = 30 * time.Second
	idleTimeout       = 60 * time.Second
	shutdownTimeout   = 5 * time.Second
	minWatchInterval  = 100 * time.Millisecond
	msgErrText        = "%v"

	flagRoot       = "--root"
	flagHost       = "--host"
	flagPort       = "--port"
	flagToken      = "--token"
	flagCheck      = "--check"
	flagMaxBundles = "--max-bundles"
	flagInterval   = "--interval"
	flagSweep      = "--sweep"
	flagNoWatch    = "--no-watch"
	flagJSON       = "--json"
	flagDepth      = "--depth"
	flagMaxVisits  = "--max-visits"
	flagMaxRepos   = "--max-repos"
	flagRediscover = "--rediscover"
	flagNoRegistry = "--no-registry"
	flagAllowPost  = "--allow-post"
	flagEmbed      = "--embed-vscode"
	flagReadOnly   = posture.FlagReadOnly

	codeBadRoot           = "bad-root"
	codeServeListenFailed = "serve-listen-failed"

	maxPort = 65535
)

type startError string

// Error renders the sentinel.
func (e startError) Error() string { return string(e) }

var (
	errAllowPostReadOnly    error = startError("serve: --allow-post and --read-only are mutually exclusive")
	errAllowPostNonLoopback error = startError("serve: --allow-post needs a loopback --host: a bind beyond loopback " +
		"serves read-only, because the token and CSRF token cross plain HTTP")
	errEmbedNonLoopback error = startError("serve: --embed-vscode needs a loopback --host: the editor webview " +
		"it admits is on this machine")
	errNoRoot        error = startError("serve: no root to serve")
	errNoListener    error = startError("serve: listener is not bound")
	errRange         error = startError("value out of range")
	errWatchInterval error = startError("serve: --interval must be at least 100ms")
	errWatchSweep    error = startError("serve: --sweep must be at least 100ms")
	errWatchOrder    error = startError("serve: --sweep must be at least --interval")
	errNoChanges     error = startError("serve: layer has no change stream; disable watch to serve it")
)

// Layer is the read model the transport serves. The query package implements
// it; tests substitute a failing commander through its runtime seam.
type Layer interface {
	Health(ctx context.Context) *query.View
	Roots(ctx context.Context) *query.View
	Bundles(ctx context.Context, pattern string) (*query.View, error)
	Detail(ctx context.Context, rootID, bundle string) (*query.View, error)
	Diff(ctx context.Context, rootID, bundle string) (*query.View, error)
	Compare(ctx context.Context, rootID, bundle, baseline string) (*query.View, error)
	Copy(ctx context.Context, rootID, bundle, sig string) (*query.View, error)
	Show(ctx context.Context, rootID, bundle, sig string) (*query.View, error)
	Reproduction(ctx context.Context, rootID, bundle, sig string) ([]byte, error)
	Cost(ctx context.Context, by string) (*query.View, error)
	Precision(ctx context.Context, by string) (*query.View, error)
	RootByID(id string) (string, bool)
	ResolveBundle(rootID, bundle string) (string, string, error)
	Invalidate()
}

type changeSource interface {
	Changes(ctx context.Context) <-chan query.Change
}

// Config is one server's resolved start state.
type Config struct { //nolint:govet // start snapshot; field order mirrors the flag table
	Env               map[string]string
	Effective         core.Effective
	Root              string
	InstallRoot       string
	Host              string
	Port              int
	Token             string
	Check             string
	MaxBundles        int
	Interval          time.Duration
	Sweep             time.Duration
	NoWatch           bool
	Heartbeat         time.Duration
	Version           string
	Now               func() time.Time
	Layer             Layer
	ReadOnly          bool
	AllowPost         bool
	EmbedVSCode       bool
	VerifyRunner      VerifyRunner
	PostPreviewRunner PostPreviewRunner
	PostSubmitRunner  PostSubmitRunner
	LockWait          time.Duration
	PostTimeout       time.Duration
}

// Server is one bound (or about-to-bind) listener. Its route table is the
// only registration point: a handler outside it cannot exist.
type Server struct { //nolint:govet // grouped by listener, allowlists, and injected seams
	cfg               Config
	token             string
	csrf              string
	now               func() time.Time
	layer             Layer
	mu                sync.RWMutex
	listener          net.Listener
	port              int
	drainTimeout      time.Duration
	heartbeat         time.Duration
	streamsDone       chan struct{}
	streamsStop       sync.Once
	events            *eventBroker
	hosts             map[string]bool
	origins           map[string]bool
	verifyRunner      VerifyRunner
	postPreviewRunner PostPreviewRunner
	postSubmitRunner  PostSubmitRunner
	submitDeadline    func(context.Context) (context.Context, context.CancelFunc)
	previews          *previewStore
	jobs              *jobManager
	stopping          chan struct{}
	stoppingOnce      sync.Once
	rule              posture.Rule
}

// New builds a server over one root (or the injected layer) and mints its
// token when none was supplied.
func New(cfg *Config) (*Server, error) {
	if err := validateStartConfig(cfg); err != nil {
		return nil, err
	}
	applyServerDefaults(cfg)
	layer, err := configuredLayer(cfg)
	if err != nil {
		return nil, err
	}
	token := cfg.Token
	if token == "" {
		token = newToken()
	}
	rule := cfg.rule()
	var csrf string
	if rule.LocalWrites() {
		csrf = newToken()
	}
	server := &Server{
		stopping:          make(chan struct{}),
		rule:              rule,
		cfg:               *cfg,
		token:             token,
		csrf:              csrf,
		now:               cfg.Now,
		layer:             layer,
		port:              cfg.Port,
		drainTimeout:      shutdownTimeout,
		heartbeat:         cfg.Heartbeat,
		streamsDone:       make(chan struct{}),
		events:            newEventBroker(),
		verifyRunner:      cfg.VerifyRunner,
		postPreviewRunner: cfg.PostPreviewRunner,
		postSubmitRunner:  cfg.PostSubmitRunner,
	}
	server.cfg.Env = maps.Clone(cfg.Env)
	server.previews = newPreviewStore(cfg)
	if server.verifyRunner == nil {
		server.verifyRunner = prodVerifyRunner
	}
	if server.postPreviewRunner == nil {
		server.postPreviewRunner = prodPostPreviewRunner
	}
	if server.postSubmitRunner == nil {
		server.postSubmitRunner = prodPostSubmitRunner
	}
	server.jobs = newJobManager(server)
	server.refreshAllowlists()
	return server, nil
}

func (c *Config) loopbackBind() bool { return c.Host == "" || isLoopback(c.Host) }

func (c *Config) rule() posture.Rule {
	return posture.Rule{ReadOnly: c.ReadOnly || !c.loopbackBind(), HostPostOptIn: c.AllowPost}
}

func validateStartConfig(cfg *Config) error {
	if cfg.ReadOnly && cfg.AllowPost {
		return errAllowPostReadOnly
	}
	if cfg.AllowPost && !cfg.loopbackBind() {
		return errAllowPostNonLoopback
	}
	if cfg.EmbedVSCode && !cfg.loopbackBind() {
		return errEmbedNonLoopback
	}
	return nil
}

func applyServerDefaults(cfg *Config) {
	if cfg.Host == "" {
		cfg.Host = defaultHost
	}
	if cfg.Check == "" {
		cfg.Check = defaultCheck
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	applyCarriedDefaults(cfg)
	if cfg.Heartbeat <= 0 {
		cfg.Heartbeat = defaultHeartbeat
	}
	if cfg.Interval <= 0 {
		cfg.Interval = time.Second
	}
	if cfg.Sweep <= 0 {
		cfg.Sweep = query.DefaultSweep
	}
}

func applyCarriedDefaults(cfg *Config) {
	if cfg.Env == nil {
		cfg.Env = map[string]string{}
	}
	if cfg.Effective == (core.Effective{}) {
		cfg.Effective = core.Defaults()
	}
}

func configuredLayer(cfg *Config) (Layer, error) {
	if err := validateWatchConfig(cfg); err != nil {
		return nil, err
	}
	if cfg.Layer != nil {
		if err := validateLayerWatch(cfg.Layer, cfg.NoWatch); err != nil {
			return nil, err
		}
		return cfg.Layer, nil
	}
	if cfg.Root == "" {
		return nil, errNoRoot
	}
	return query.New(query.Snapshot{
		Version: cfg.Version,
		Roots:   []query.Root{{Path: cfg.Root}},
		Runtime: &core.Runtime{Now: cfg.Now},
	}, query.Options{
		Check: cfg.Check, MaxBundles: cfg.MaxBundles, NoWatch: cfg.NoWatch,
		Interval: cfg.Interval, Sweep: cfg.Sweep, Clock: cfg.Now, Verb: verbServe,
	}), nil
}

func validateWatchConfig(cfg *Config) error {
	if cfg.Interval < minWatchInterval {
		return errWatchInterval
	}
	if cfg.Sweep < minWatchInterval {
		return errWatchSweep
	}
	if cfg.Sweep < cfg.Interval {
		return errWatchOrder
	}
	return nil
}

func validateLayerWatch(layer Layer, noWatch bool) error {
	if noWatch {
		return nil
	}
	if _, ok := layer.(changeSource); !ok {
		return errNoChanges
	}
	return nil
}

// Listen binds the configured address and records the kernel-assigned port.
func (s *Server) Listen(ctx context.Context) error {
	address := net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port))
	var listenConfig net.ListenConfig
	listener, err := listenConfig.Listen(ctx, "tcp", address)
	if err != nil {
		return jq.Sealed("serve: listen on "+address, err)
	}
	port := s.cfg.Port
	if tcp, ok := listener.Addr().(*net.TCPAddr); ok {
		port = tcp.Port
	}
	s.mu.Lock()
	s.listener = listener
	s.port = port
	s.mu.Unlock()
	s.refreshAllowlists()
	return nil
}

// Addr is the host:port the start line and the JSON envelope publish.
func (s *Server) Addr() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.port))
}

func (s *Server) runtime() *core.Runtime {
	return &core.Runtime{Now: s.now, Env: maps.Clone(s.cfg.Env)}
}

// URL is the token-bearing start URL. It is the only place the capability is
// printed.
func (s *Server) URL() string {
	s.mu.RLock()
	port := s.port
	s.mu.RUnlock()
	host := net.JoinHostPort(startHost(s.cfg.Host), strconv.Itoa(port))
	return "http://" + host + "/?token=" + url.QueryEscape(s.token)
}

// Close releases the listener; an already-closed listener is not an error.
func (s *Server) Close() error {
	s.beginStop()
	s.mu.RLock()
	listener := s.listener
	s.mu.RUnlock()
	if listener == nil {
		return nil
	}
	if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		return jq.Sealed("serve: close listener", err)
	}
	return nil
}

// Serve blocks until ctx is canceled, then drains the listener within the
// shutdown bound.
func (s *Server) Serve(ctx context.Context) error {
	s.mu.RLock()
	listener := s.listener
	s.mu.RUnlock()
	if listener == nil {
		return errNoListener
	}
	server := newHTTPServer(s.Handler())
	server.RegisterOnShutdown(s.stopEventStreams)
	watchCtx, cancelWatch := context.WithCancel(ctx)
	watchDone := make(chan struct{})
	if s.cfg.NoWatch {
		close(watchDone)
	} else {
		go func() {
			defer close(watchDone)
			s.pumpChanges(watchCtx)
		}()
	}
	defer func() {
		s.beginStop()
		cancelWatch()
		<-watchDone
		s.jobs.stop()
	}()
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(listener) }()
	select {
	case <-ctx.Done():
		s.beginStop()
		return s.drain(ctx, server)
	case err := <-serveErr:
		s.stopEventStreams()
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return jq.Sealed("serve: http listener", err)
	}
}

func (s *Server) beginStop() {
	s.stoppingOnce.Do(func() { close(s.stopping) })
}

func (s *Server) stopEventStreams() {
	s.streamsStop.Do(func() { close(s.streamsDone) })
}

func (s *Server) drain(ctx context.Context, server *http.Server) error {
	timeout, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.drainTimeout)
	defer cancel()
	if err := server.Shutdown(timeout); err != nil {
		if cerr := server.Close(); cerr != nil {
			return jq.Sealed("serve: close after a failed shutdown", cerr)
		}
		return jq.Sealed("serve: shutdown", err)
	}
	return nil
}

func newHTTPServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		IdleTimeout:       idleTimeout,
	}
}

// Request carries the CLI's resolved build version and environment into the
// adapter; the root comes from the parsed flags.
type Request struct {
	Env         map[string]string
	Version     string
	InstallRoot string
}

type serveOptions struct { //nolint:govet // field order mirrors the flag table
	root                       string
	host                       string
	port                       int
	token                      string
	tokenSet                   bool
	check                      string
	maxBundles                 int
	depth, maxVisits, maxRepos int
	rediscover, noRegistry     bool
	readOnly                   bool
	allowPost                  bool
	embedVSCode                bool
	interval                   time.Duration
	sweep                      time.Duration
	noWatch                    bool
	layer                      Layer
}

// Run executes `serve [flags]`, returning the process exit code: 0 after a
// clean shutdown, 3 when the root context was canceled, 2 for argv shape,
// and 1 for a start refusal.
func Run(ctx context.Context, r *cli.Runner, args []string, req Request) int {
	opts, code, done := parseFlags(r, args)
	if done {
		return code
	}
	root, ref := resolveRoot(ctx, opts.root, verbServe)
	if ref != nil {
		return r.Refuse(ref)
	}
	warnExposure(r, &opts)
	if opts.root != "" {
		layer, err := discoveryLayer(root, r.Now, req, &opts, verbServe)
		if err != nil {
			return r.Refuse(&cli.RefusalError{Code: codeBadRoot, Message: core.Msgf(msgErrText, err)})
		}
		opts.layer = layer
	}
	server, code, ok := start(ctx, r, &opts, root, req)
	if !ok {
		return code
	}
	defer func() { _ = server.Close() }()
	announce(r, server)
	err := server.Serve(ctx)
	if err != nil {
		fmt.Fprintln(r.Diag, err)
	}
	return serveExit(ctx, err)
}

func discoveryLayer(
	root string, now func() time.Time, req Request, opts *serveOptions, startupVerb string,
) (*query.Layer, error) {
	discoveryOptions := query.DiscoveryOptions{
		Depth: opts.depth, MaxVisits: opts.maxVisits, MaxRepos: opts.maxRepos, Now: now(), Verb: verbServe,
	}
	var discovery query.Discovery
	var err error
	home, _ := os.UserHomeDir() //nolint:errcheck // no home leaves no registry path, handled below
	registryPath := config.RegistryPath(home, os.Getenv("XDG_CONFIG_HOME"))
	switch {
	case opts.noRegistry:
		discovery, err = query.DiscoverCached(root, discoveryOptions, "", opts.rediscover, true)
	case registryPath == "":
		discovery, err = query.Discover(root, discoveryOptions)
		if err == nil {
			discovery.Warnings = append(discovery.Warnings, "serve: home directory unavailable; discovery registry disabled")
		}
	default:
		discovery, err = query.DiscoverCached(root, discoveryOptions, registryPath, opts.rediscover, false)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: discover repositories: %w", startupVerb, err) //nolint:wrapcheck // adds the caller context.
	}
	return query.New(query.Snapshot{
		Version: req.Version, Roots: discovery.Roots, Runtime: &core.Runtime{Now: now}, Discovery: discovery,
	}, query.Options{
		Check: opts.check, MaxBundles: opts.maxBundles, NoWatch: opts.noWatch,
		Interval: opts.interval, Sweep: opts.sweep, Clock: now, Verb: verbServe,
	}), nil
}

func serveExit(ctx context.Context, err error) int {
	if ctx.Err() != nil {
		return cli.ExitBroke
	}
	if err != nil {
		return cli.ExitRefused
	}
	return cli.ExitOK
}

func warnExposure(r *cli.Runner, opts *serveOptions) {
	if opts.tokenSet {
		r.Warn("serve: --token is visible in your process list and shell history")
	}
	if !isLoopback(opts.host) {
		r.Warn("serve: binding " + opts.host + " exposes the read-only surface beyond loopback " +
			"over plain HTTP; the token and session cookie are not encrypted")
		if !opts.readOnly {
			r.Warn("serve: " + opts.host + " is not loopback, so this server runs read-only: " +
				"writes would cross plain HTTP, where the token and CSRF token can be sniffed; " +
				"bind 127.0.0.1 for local triage")
		}
	}
}

func start(
	ctx context.Context, r *cli.Runner, opts *serveOptions, root string, req Request,
) (*Server, int, bool) {
	server, err := New(&Config{
		Root: root, Host: opts.host, Port: opts.port, Token: opts.token,
		Check: opts.check, MaxBundles: opts.maxBundles, Interval: opts.interval,
		Sweep: opts.sweep, NoWatch: opts.noWatch, Version: req.Version, Now: r.Now,
		Layer: opts.layer, ReadOnly: opts.readOnly, AllowPost: opts.allowPost, EmbedVSCode: opts.embedVSCode,
		Env: req.Env, Effective: r.Effective, InstallRoot: req.InstallRoot,
	})
	if err != nil {
		if badStartFlags(err) {
			return nil, r.Refuse(&cli.RefusalError{Code: "bad-flags", Message: core.Msgf(msgErrText, err)}), false
		}
		return nil, r.Refuse(&cli.RefusalError{Code: codeServeListenFailed, Message: core.Msgf(msgErrText, err)}), false
	}
	if err := server.Listen(ctx); err != nil {
		return nil, r.Refuse(&cli.RefusalError{Code: codeServeListenFailed, Message: core.Msgf(msgErrText, err)}), false
	}
	return server, 0, true
}

func badStartFlags(err error) bool {
	return errors.Is(err, errAllowPostReadOnly) || errors.Is(err, errAllowPostNonLoopback) ||
		errors.Is(err, errEmbedNonLoopback)
}

func announce(r *cli.Runner, server *Server) {
	if r.JSONMode {
		data := jq.NewObj(
			"url", server.URL(),
			"listen", server.Addr(),
			"read_only", !server.rule.LocalWrites(),
			"allow_post", server.cfg.AllowPost,
			"partial", false,
			"sources", []any{},
			"errors", []any{},
		)
		r.Emit("serve", "", "", cli.NowUTC(r.Now()), "",
			r.Warnings, data)
		return
	}
	fmt.Fprintln(r.Human, core.Msgf("serve: %s", server.URL()))
	mode := "read-only; Ctrl-C stops"
	if server.rule.HostPost() {
		mode = "interactive with host posting enabled; Ctrl-C stops"
	} else if server.rule.LocalWrites() {
		mode = "interactive (local triage & KB writes enabled); Ctrl-C stops"
	}
	fmt.Fprintln(r.Diag, core.Msgf("serve: listening on %s (%s)", server.Addr(), mode))
}

func resolveRoot(ctx context.Context, given, verb string) (string, *cli.RefusalError) {
	if given != "" {
		return resolveGivenRoot(given, verb)
	}
	return resolveProbeRoot(ctx, verb)
}

func resolveGivenRoot(given, verb string) (string, *cli.RefusalError) {
	abs, err := filepath.Abs(given)
	if err != nil {
		return "", &cli.RefusalError{Code: codeBadRoot, Message: core.Msgf(
			"%s: --root %s is not addressable: %s", verb, given, err.Error())}
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", &cli.RefusalError{Code: codeBadRoot, Message: core.Msgf("%s: --root %s does not exist or is unreadable", verb, abs)}
	}
	if !info.IsDir() {
		return "", &cli.RefusalError{Code: codeBadRoot, Message: core.Msgf("%s: --root %s is not a directory", verb, abs)}
	}
	return abs, nil
}

func resolveProbeRoot(ctx context.Context, verb string) (string, *cli.RefusalError) {
	root, err := readcommon.RepoRoot(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return "", &cli.RefusalError{Code: cli.CodeCanceled, Message: core.Msgf("canceled before %s completed", verb)}
		}
		return "", &cli.RefusalError{Code: "not-a-repo", Message: core.Msgf(msgErrText, err)}
	}
	abs, aerr := filepath.Abs(root)
	if aerr != nil {
		return "", &cli.RefusalError{Code: codeBadRoot, Message: core.Msgf(
			"%s: repository root %s is not addressable: %s", verb, root, aerr.Error())}
	}
	return abs, nil
}

func parseFlags(r *cli.Runner, args []string) (serveOptions, int, bool) {
	opts := serveOptions{
		host: defaultHost, check: defaultCheck, maxBundles: query.DefaultMaxBundles,
		interval: time.Second, sweep: query.DefaultSweep,
		depth: query.DefaultDiscoveryDepth, maxVisits: query.DefaultMaxVisits, maxRepos: query.DefaultMaxRepos,
	}
	for i := 0; i < len(args); i++ {
		next, code, done := parseFlag(r, &opts, args, i)
		if done {
			return opts, code, true
		}
		i = next
	}
	if opts.sweep < opts.interval {
		return opts, usage(r, "serve: --sweep must be at least --interval"), true
	}
	return opts, 0, false
}

func parseFlag(r *cli.Runner, opts *serveOptions, args []string, i int) (int, int, bool) {
	name := args[i]
	switch name {
	case flagJSON:
		return i, 0, false
	case flagNoWatch:
		opts.noWatch = true
		return i, 0, false
	case flagRediscover:
		opts.rediscover = true
		return i, 0, false
	case flagNoRegistry:
		opts.noRegistry = true
		return i, 0, false
	case flagReadOnly:
		opts.readOnly = true
		return i, 0, false
	case flagAllowPost:
		opts.allowPost = true
		return i, 0, false
	case flagEmbed:
		opts.embedVSCode = true
		return i, 0, false
	case flagRoot, flagHost, flagPort, flagToken, flagCheck, flagMaxBundles, flagInterval, flagSweep,
		flagDepth, flagMaxVisits, flagMaxRepos:
		value, next, uerr := cli.FlagValue(args, i, name, flagWants(name))
		if uerr != nil {
			return i, r.ReportUsage(uerr), true
		}
		code, done := applyFlag(r, opts, name, value)
		return next, code, done
	default:
		return i, r.ReportUsage(&cli.UsageError{Message: core.Msgf(
			"unknown flag '%s' for serve (want --root, --depth, --max-visits, --max-repos, "+
				"--rediscover, --no-registry, --host, --port, --token, --check, --max-bundles, "+
				"--interval, --sweep, --no-watch, --read-only, --allow-post, --embed-vscode, --json)", name)}), true
	}
}

func flagWants(name string) string {
	switch name {
	case flagPort, flagDepth, flagMaxVisits, flagMaxRepos:
		return "<n>"
	case flagMaxBundles:
		return "<n>"
	case flagInterval, flagSweep:
		return "<duration>"
	case flagCheck:
		return "critical|important|informational"
	case flagToken:
		return "<token>"
	default:
		return "<dir>"
	}
}

func applyFlag(r *cli.Runner, opts *serveOptions, name, value string) (int, bool) {
	switch name {
	case flagRoot:
		opts.root = value
	case flagHost:
		return applyHost(r, opts, value)
	case flagToken:
		return applyToken(r, opts, value)
	case flagPort:
		return applyPort(r, opts, value)
	case flagMaxBundles:
		return applyMaxBundles(r, opts, value)
	case flagInterval:
		return applyDuration(r, name, value, &opts.interval)
	case flagSweep:
		return applyDuration(r, name, value, &opts.sweep)
	case flagCheck:
		return applyCheck(r, opts, value)
	case flagDepth, flagMaxVisits, flagMaxRepos:
		return applyDiscoveryFlag(r, opts, name, value)
	}
	return 0, false
}

func applyDiscoveryFlag(r *cli.Runner, opts *serveOptions, name, value string) (int, bool) {
	minimum := 1
	maximum := 0
	if name == flagDepth {
		minimum, maximum = 0, query.MaxDiscoveryDepth
	}
	n, err := parseNumber(value, minimum, maximum)
	if err != nil {
		return usage(r, "serve: invalid "+name+" value "+value), true
	}
	switch name {
	case flagDepth:
		opts.depth = n
	case flagMaxVisits:
		opts.maxVisits = n
	case flagMaxRepos:
		opts.maxRepos = n
	}
	return 0, false
}

func applyDuration(r *cli.Runner, name, value string, target *time.Duration) (int, bool) {
	duration, err := time.ParseDuration(value)
	if err != nil || duration <= 0 {
		return usage(r, "serve: "+name+" wants a positive duration"), true
	}
	if name == flagInterval && duration < minWatchInterval {
		return usage(r, "serve: --interval must be at least 100ms"), true
	}
	*target = duration
	return 0, false
}

func applyHost(r *cli.Runner, opts *serveOptions, value string) (int, bool) {
	if value == "" {
		return usage(r, "serve: --host wants a non-empty address"), true
	}
	opts.host = value
	return 0, false
}

func applyToken(r *cli.Runner, opts *serveOptions, value string) (int, bool) {
	if value == "" {
		return usage(r, "serve: --token wants a non-empty value (omit the flag for a random token)"), true
	}
	//nolint:gosec // the cookie is never written; Valid only checks the value grammar net/http will serialize.
	if err := (&http.Cookie{Name: "verdict_session", Value: value}).Valid(); err != nil {
		return usage(r, "serve: --token is not a valid session-cookie value "+
			"(no quote, backslash, semicolon, or control byte)"), true
	}
	opts.token = value
	opts.tokenSet = true
	return 0, false
}

func applyPort(r *cli.Runner, opts *serveOptions, value string) (int, bool) {
	port, err := parseNumber(value, 0, maxPort)
	if err != nil {
		return usage(r, "serve: --port "+value+" is not a port (want 0-65535)"), true
	}
	opts.port = port
	return 0, false
}

func applyMaxBundles(r *cli.Runner, opts *serveOptions, value string) (int, bool) {
	bundles, err := parseNumber(value, 1, 0)
	if err != nil {
		return usage(r, "serve: --max-bundles "+value+" is not a positive count"), true
	}
	opts.maxBundles = bundles
	return 0, false
}

func applyCheck(r *cli.Runner, opts *serveOptions, value string) (int, bool) {
	if !core.ValidTier(value) {
		return usage(r, "serve: unknown --check tier '"+value+"' (want critical|important|informational)"), true
	}
	opts.check = value
	return 0, false
}

func parseNumber(value string, minimum, maximum int) (int, error) {
	number, err := strconv.Atoi(value)
	if err != nil {
		return 0, jq.Sealed("parse "+value, err)
	}
	if number < minimum || (maximum > 0 && number > maximum) {
		return 0, errRange
	}
	return number, nil
}

func usage(r *cli.Runner, message string) int {
	return r.ReportUsage(&cli.UsageError{Message: core.Msgf("%s", message)})
}
