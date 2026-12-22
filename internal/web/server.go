package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/shanmugakrishnan/vpspanel/internal/auth"
	"github.com/shanmugakrishnan/vpspanel/internal/compose"
	"github.com/shanmugakrishnan/vpspanel/internal/config"
	"github.com/shanmugakrishnan/vpspanel/internal/docker"
	"github.com/shanmugakrishnan/vpspanel/internal/store"
	"github.com/shanmugakrishnan/vpspanel/internal/telemetry"
)

// Server wires HTTP routes, embedded templates, SSE streams, and HTMX partials.
type Server struct {
	cfg       *config.Config
	store     *store.Store
	auth      *auth.Manager
	telemetry *telemetry.Collector
	docker    *docker.Client
	compose   *compose.Manager
	templates map[string]*template.Template
	partials  *template.Template
}

// NewServer constructs the web server and parses embedded HTML templates.
func NewServer(
	cfg *config.Config,
	st *store.Store,
	am *auth.Manager,
	tel *telemetry.Collector,
	dk *docker.Client,
	cm *compose.Manager,
) (*Server, error) {
	funcs := template.FuncMap{
		"fmtTime": func(t time.Time) string {
			if t.IsZero() {
				return "-"
			}
			return t.Local().Format("2006-01-02 15:04:05")
		},
		"join": strings.Join,
		"stateClass": func(state string) string {
			switch strings.ToLower(state) {
			case "running":
				return "badge-ok"
			case "restarting", "paused":
				return "badge-warn"
			default:
				return "badge-bad"
			}
		},
		"shortName": func(s string) string {
			if len(s) > 48 {
				return s[:45] + "..."
			}
			return s
		},
	}

	pages := []string{"dashboard.html", "containers.html", "stacks.html", "audit.html"}
	templates := make(map[string]*template.Template, len(pages)+1)

	for _, page := range pages {
		tmpl, err := template.New("").Funcs(funcs).ParseFS(
			EmbeddedFS,
			"templates/layout.html",
			"templates/partials.html",
			"templates/"+page,
		)
		if err != nil {
			return nil, fmt.Errorf("parse template %s: %w", page, err)
		}
		templates[page] = tmpl
	}

	loginTmpl, err := template.New("").Funcs(funcs).ParseFS(EmbeddedFS, "templates/login.html")
	if err != nil {
		return nil, fmt.Errorf("parse login template: %w", err)
	}
	templates["login.html"] = loginTmpl

	partials, err := template.New("").Funcs(funcs).ParseFS(EmbeddedFS, "templates/partials.html")
	if err != nil {
		return nil, fmt.Errorf("parse partials template: %w", err)
	}

	return &Server{
		cfg:       cfg,
		store:     st,
		auth:      am,
		telemetry: tel,
		docker:    dk,
		compose:   cm,
		templates: templates,
		partials:  partials,
	}, nil
}

// Handler returns the root HTTP handler with security headers applied.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Static embedded assets
	staticSub, err := fs.Sub(EmbeddedFS, "static")
	if err == nil {
		mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.FS(staticSub))))
	}

	// Health check (unauthenticated, no sensitive data)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	// Auth routes
	mux.HandleFunc("GET /login", s.handleLoginPage)
	mux.HandleFunc("POST /login", s.handleLoginSubmit)
	mux.HandleFunc("POST /setup", s.handleSetupSubmit)
	mux.HandleFunc("POST /logout", s.auth.RequireCSRF(s.handleLogout))

	// Page routes
	mux.HandleFunc("GET /{$}", s.auth.RequireAuth(s.handleDashboard))
	mux.HandleFunc("GET /containers", s.auth.RequireAuth(s.handleContainersPage))
	mux.HandleFunc("GET /stacks", s.auth.RequireAuth(s.handleStacksPage))
	mux.HandleFunc("GET /audit", s.auth.RequireAuth(s.handleAuditPage))

	// HTMX partials & actions
	mux.HandleFunc("GET /partials/containers", s.auth.RequireAuth(s.handleContainersPartial))
	mux.HandleFunc("POST /api/containers/{id}/{action}", s.auth.RequireCSRF(s.handleContainerAction))

	mux.HandleFunc("GET /partials/stacks/{name}", s.auth.RequireAuth(s.handleStackDetailPartial))
	mux.HandleFunc("POST /api/stacks/{name}/action/{action}", s.auth.RequireCSRF(s.handleStackAction))
	mux.HandleFunc("POST /api/stacks/{name}/save/compose", s.auth.RequireCSRF(s.handleStackSaveCompose))
	mux.HandleFunc("POST /api/stacks/{name}/save/env", s.auth.RequireCSRF(s.handleStackSaveEnv))

	// SSE real-time streams
	mux.HandleFunc("GET /api/telemetry/stream", s.auth.RequireAuth(s.handleTelemetryStream))
	mux.HandleFunc("GET /api/containers/{id}/logs", s.auth.RequireAuth(s.handleContainerLogsStream))

	return auth.SecurityHeaders(mux)
}

type pageData struct {
	AppName     string
	ServerLabel string
	ActiveNav   string
	Username    string
	CSRFToken   string
	AppsDir     string
	Snap        telemetry.Snapshot
	Containers  []docker.Container
	DockerErr   string
	Stacks      []compose.Stack
	StacksErr   string
	AuditLogs   []store.AuditLog
	Selected    string
}

func (s *Server) baseData(r *http.Request, activeNav string) pageData {
	sess := auth.SessionFromContext(r.Context())
	d := pageData{
		AppName:     s.cfg.AppName,
		ServerLabel: s.cfg.ServerLabel,
		ActiveNav:   activeNav,
		AppsDir:     s.cfg.AppsDir,
	}
	if sess != nil {
		d.Username = sess.Username
		d.CSRFToken = sess.CSRFToken
	}
	return d
}

func (s *Server) renderPage(w http.ResponseWriter, name string, data any) {
	tmpl, ok := s.templates[name]
	if !ok {
		http.Error(w, "template not found", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := tmpl.ExecuteTemplate(w, "layout.html", data); err != nil {
		slog.Error("render template", "template", name, "err", err)
	}
}

func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	if s.auth.CurrentSession(r) != nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	hasUser, err := s.store.HasAnyUser()
	if err != nil {
		http.Error(w, "database error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.templates["login.html"].ExecuteTemplate(w, "login.html", map[string]any{
		"AppName":     s.cfg.AppName,
		"ServerLabel": s.cfg.ServerLabel,
		"NeedsSetup":  !hasUser,
		"DefaultUser": s.cfg.AdminUser,
		"Error":       r.URL.Query().Get("err"),
	})
}

func (s *Server) handleSetupSubmit(w http.ResponseWriter, r *http.Request) {
	hasUser, err := s.store.HasAnyUser()
	if err != nil {
		http.Error(w, "database error", http.StatusInternalServerError)
		return
	}
	if hasUser {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Redirect(w, r, "/login?err=invalid+form", http.StatusSeeOther)
		return
	}
	username := strings.TrimSpace(r.FormValue("username"))
	password := r.FormValue("password")
	confirm := r.FormValue("confirm")

	if len(username) < 3 || len(username) > 64 {
		http.Redirect(w, r, "/login?err=username+must+be+3-64+characters", http.StatusSeeOther)
		return
	}
	if len(password) < 10 {
		http.Redirect(w, r, "/login?err=password+must+be+at+least+10+characters", http.StatusSeeOther)
		return
	}
	if password != confirm {
		http.Redirect(w, r, "/login?err=passwords+do+not+match", http.StatusSeeOther)
		return
	}

	hash, err := auth.HashPassword(password)
	if err != nil {
		http.Error(w, "failed to hash password", http.StatusInternalServerError)
		return
	}
	user, err := s.store.CreateUser(username, hash)
	if err != nil {
		http.Redirect(w, r, "/login?err=could+not+create+admin+user", http.StatusSeeOther)
		return
	}
	if _, err := s.auth.CreateSession(w, r, user.ID); err != nil {
		http.Error(w, "failed to create session", http.StatusInternalServerError)
		return
	}
	s.store.LogAudit(username, "setup", "admin", "initial admin account created", s.auth.ClientIP(r))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleLoginSubmit(w http.ResponseWriter, r *http.Request) {
	ip := s.auth.ClientIP(r)
	if ok, wait := s.auth.Limiter.Allow(ip); !ok {
		msg := fmt.Sprintf("Too many failed attempts. Try again in %d seconds.", int(wait.Seconds())+1)
		w.WriteHeader(http.StatusTooManyRequests)
		_ = s.templates["login.html"].ExecuteTemplate(w, "login.html", map[string]any{
			"AppName":     s.cfg.AppName,
			"ServerLabel": s.cfg.ServerLabel,
			"NeedsSetup":  false,
			"Error":       msg,
		})
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Redirect(w, r, "/login?err=invalid+request", http.StatusSeeOther)
		return
	}
	username := strings.TrimSpace(r.FormValue("username"))
	password := r.FormValue("password")

	user, err := s.store.GetUserByUsername(username)
	if err != nil {
		s.auth.Limiter.RecordFailure(ip)
		s.store.LogAudit(username, "login_failed", "auth", "unknown user", ip)
		http.Redirect(w, r, "/login?err=invalid+username+or+password", http.StatusSeeOther)
		return
	}
	match, err := auth.VerifyPassword(password, user.PasswordHash)
	if err != nil || !match {
		s.auth.Limiter.RecordFailure(ip)
		s.store.LogAudit(username, "login_failed", "auth", "bad password", ip)
		http.Redirect(w, r, "/login?err=invalid+username+or+password", http.StatusSeeOther)
		return
	}

	s.auth.Limiter.Reset(ip)
	if _, err := s.auth.CreateSession(w, r, user.ID); err != nil {
		http.Error(w, "failed to create session", http.StatusInternalServerError)
		return
	}
	s.store.LogAudit(username, "login", "auth", "signed in", ip)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	sess := auth.SessionFromContext(r.Context())
	if sess != nil {
		s.store.LogAudit(sess.Username, "logout", "auth", "signed out", s.auth.ClientIP(r))
	}
	s.auth.ClearSession(w, r)
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", "/login")
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	data := s.baseData(r, "dashboard")
	data.Snap = s.telemetry.Collect()

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	containers, err := s.docker.ListContainers(ctx)
	if err != nil {
		data.DockerErr = err.Error()
	} else {
		data.Containers = containers
	}

	logs, _ := s.store.ListAuditLogs(8)
	data.AuditLogs = logs

	s.renderPage(w, "dashboard.html", data)
}

func (s *Server) handleContainersPage(w http.ResponseWriter, r *http.Request) {
	data := s.baseData(r, "containers")
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	containers, err := s.docker.ListContainers(ctx)
	if err != nil {
		data.DockerErr = err.Error()
	} else {
		data.Containers = containers
	}
	s.renderPage(w, "containers.html", data)
}

func (s *Server) handleContainersPartial(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	containers, err := s.docker.ListContainers(ctx)
	var dockerErr string
	if err != nil {
		dockerErr = err.Error()
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.partials.ExecuteTemplate(w, "containers_table", map[string]any{
		"Containers": containers,
		"DockerErr":  dockerErr,
	})
}

func (s *Server) handleContainerAction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	action := r.PathValue("action")
	sess := auth.SessionFromContext(r.Context())

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	var flash, flashKind string
	if err := s.docker.ContainerAction(ctx, id, action); err != nil {
		slog.Warn("container action failed", "id", id, "action", action, "err", err)
		s.store.LogAudit(sess.Username, "container_"+action+"_failed", id, err.Error(), s.auth.ClientIP(r))
		flash = fmt.Sprintf("Failed to %s %s: %v", action, id, err)
		flashKind = "err"
	} else {
		s.store.LogAudit(sess.Username, "container_"+action, id, "ok", s.auth.ClientIP(r))
		flash = fmt.Sprintf("Executed '%s' on %s", action, id)
		flashKind = "ok"
	}

	containers, err := s.docker.ListContainers(ctx)
	var dockerErr string
	if err != nil {
		dockerErr = err.Error()
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.partials.ExecuteTemplate(w, "containers_table", map[string]any{
		"Containers": containers,
		"DockerErr":  dockerErr,
		"Flash":      flash,
		"FlashKind":  flashKind,
	})
}

func (s *Server) handleStacksPage(w http.ResponseWriter, r *http.Request) {
	data := s.baseData(r, "stacks")
	stacks, err := s.compose.ListStacks()
	if err != nil {
		data.StacksErr = err.Error()
	} else {
		data.Stacks = stacks
	}
	data.Selected = r.URL.Query().Get("stack")
	if data.Selected == "" && len(stacks) > 0 {
		data.Selected = stacks[0].Name
	}
	s.renderPage(w, "stacks.html", data)
}

func (s *Server) handleStackDetailPartial(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	stack, composeYAML, envText, err := s.compose.ReadFiles(name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.partials.ExecuteTemplate(w, "stack_detail", map[string]any{
		"Stack":       stack,
		"ComposeYAML": composeYAML,
		"EnvText":     envText,
	})
}

func (s *Server) handleStackAction(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	action := r.PathValue("action")
	sess := auth.SessionFromContext(r.Context())

	output, err := s.compose.RunAction(r.Context(), name, action)
	kind := "ok"
	if err != nil {
		kind = "err"
		s.store.LogAudit(sess.Username, "stack_"+action+"_failed", name, err.Error(), s.auth.ClientIP(r))
	} else {
		s.store.LogAudit(sess.Username, "stack_"+action, name, "ok", s.auth.ClientIP(r))
	}
	if output == "" && err == nil {
		output = fmt.Sprintf("docker compose %s completed.", action)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.partials.ExecuteTemplate(w, "stack_output", map[string]any{
		"Action": action,
		"Kind":   kind,
		"Output": output,
	})
}

func (s *Server) handleStackSaveCompose(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	sess := auth.SessionFromContext(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	content := r.FormValue("content")
	kind, msg := "ok", "Saved compose file."
	if err := s.compose.SaveComposeFile(name, content); err != nil {
		kind, msg = "err", err.Error()
	} else {
		s.store.LogAudit(sess.Username, "stack_edit_compose", name, fmt.Sprintf("%d bytes", len(content)), s.auth.ClientIP(r))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.partials.ExecuteTemplate(w, "stack_output", map[string]any{
		"Action": "save compose",
		"Kind":   kind,
		"Output": msg,
	})
}

func (s *Server) handleStackSaveEnv(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	sess := auth.SessionFromContext(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	content := r.FormValue("content")
	kind, msg := "ok", "Saved .env file (mode 0600)."
	if err := s.compose.SaveEnvFile(name, content); err != nil {
		kind, msg = "err", err.Error()
	} else {
		s.store.LogAudit(sess.Username, "stack_edit_env", name, fmt.Sprintf("%d bytes", len(content)), s.auth.ClientIP(r))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.partials.ExecuteTemplate(w, "stack_output", map[string]any{
		"Action": "save .env",
		"Kind":   kind,
		"Output": msg,
	})
}

func (s *Server) handleAuditPage(w http.ResponseWriter, r *http.Request) {
	data := s.baseData(r, "audit")
	logs, err := s.store.ListAuditLogs(150)
	if err == nil {
		data.AuditLogs = logs
	}
	s.renderPage(w, "audit.html", data)
}

func (s *Server) handleTelemetryStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	send := func() bool {
		snap := s.telemetry.Collect()
		b, err := json.Marshal(snap)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: telemetry\ndata: %s\n\n", b); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	// Send initial reading immediately, then tick.
	if !send() {
		return
	}
	ticker := time.NewTicker(s.cfg.TelemetryInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if !send() {
				return
			}
		}
	}
}

func (s *Server) handleContainerLogsStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	id := r.PathValue("id")
	tail := 200
	if t, err := strconv.Atoi(r.URL.Query().Get("tail")); err == nil && t > 0 && t <= 2000 {
		tail = t
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	err := s.docker.StreamLogs(r.Context(), id, tail, func(line string) error {
		b, _ := json.Marshal(line)
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	})
	if err != nil && !errors.Is(err, context.Canceled) && r.Context().Err() == nil {
		b, _ := json.Marshal("[error] " + err.Error())
		_, _ = fmt.Fprintf(w, "event: stream_error\ndata: %s\n\n", b)
		flusher.Flush()
	}
}
