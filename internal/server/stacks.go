package server

import (
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"

	"metronome/internal/apperr"
	"metronome/internal/modules"
)

type stackTargetInput struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

type templateInput struct {
	Name    string `json:"name"`
	Compose string `json:"compose"`
}

type envSecretInput struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Value       *string `json:"value"`
	Clear       bool    `json:"clear"`
}

type envInput struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Content     *string          `json:"content"`
	Secrets     []envSecretInput `json:"secrets"`
}

type deploymentInput struct {
	Name        string             `json:"name"`
	Template    string             `json:"template"`
	EnvFiles    []string           `json:"envFiles"`
	Targets     []stackTargetInput `json:"targets"`
	PullAlways  bool               `json:"pullAlways"`
	StopRemoved bool               `json:"stopRemoved"`
}

type templateView struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Compose     string   `json:"compose"`
	Deployments []string `json:"deployments"`
}

type envSecretView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	HasValue    bool   `json:"hasValue"`
}

type envFileView struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	HasContent  bool            `json:"hasContent"`
	Deployments []string        `json:"deployments"`
	Secrets     []envSecretView `json:"secrets"`
}

type deploymentView struct {
	ID           string                    `json:"id"`
	Name         string                    `json:"name"`
	Template     string                    `json:"template"`
	TemplateName string                    `json:"templateName"`
	EnvFiles     []string                  `json:"envFiles"`
	Targets      []modules.StackTarget     `json:"targets"`
	HostIDs      []string                  `json:"hostIds"`
	PullAlways   bool                      `json:"pullAlways"`
	RemovedHosts []string                  `json:"removedHosts,omitempty"`
	StopResults  []modules.StackHostResult `json:"stopResults,omitempty"`
}

type envFileDetail struct {
	envFileView
	Content string `json:"content"`
}

func toStackTargets(in []stackTargetInput) []modules.StackTarget {
	out := make([]modules.StackTarget, 0, len(in))
	for _, t := range in {
		out = append(out, modules.StackTarget{
			Type: strings.TrimSpace(t.Type),
			ID:   strings.TrimSpace(t.ID),
			Name: strings.TrimSpace(t.Name),
		})
	}
	return out
}

func (s *Server) listStacks(*http.Request) (int, any, error) {
	cfg, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	return http.StatusOK, map[string]any{
		"templates":   s.templateViews(cfg),
		"envFiles":    s.envFileViews(cfg),
		"deployments": s.deploymentViews(cfg),
	}, nil
}

func (s *Server) templateViews(cfg modules.StacksConfig) []templateView {
	ids := slices.SortedFunc(maps.Keys(cfg.Templates), func(a, b string) int {
		return strings.Compare(strings.ToLower(cfg.Templates[a].Name), strings.ToLower(cfg.Templates[b].Name))
	})
	out := make([]templateView, 0, len(ids))
	for _, id := range ids {
		out = append(out, s.templateView(cfg, id))
	}
	return out
}

func (s *Server) templateView(cfg modules.StacksConfig, id string) templateView {
	used := []string{}
	for depID, dep := range cfg.Deployments {
		if dep.Template == id {
			used = append(used, depID)
		}
	}
	slices.Sort(used)
	return templateView{
		ID:          id,
		Name:        cfg.Templates[id].Name,
		Compose:     modules.StackCompose(s.opts.Store, id),
		Deployments: used,
	}
}

func (s *Server) envFileViews(cfg modules.StacksConfig) []envFileView {
	names := slices.SortedFunc(maps.Keys(cfg.EnvFiles), func(a, b string) int {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	out := make([]envFileView, 0, len(names))
	for _, name := range names {
		out = append(out, s.envFileView(cfg, name))
	}
	return out
}

func (s *Server) envFileView(cfg modules.StacksConfig, name string) envFileView {
	env := cfg.EnvFiles[name]
	used := []string{}
	for depID, dep := range cfg.Deployments {
		if slices.Contains(dep.EnvFiles, name) {
			used = append(used, depID)
		}
	}
	slices.Sort(used)
	secrets := make([]envSecretView, 0, len(env.Secrets))
	for _, secret := range env.Secrets {
		secrets = append(secrets, envSecretView{
			ID:          secret.ID,
			Name:        secret.Name,
			Description: secret.Description,
			HasValue:    modules.HasEnvSecretValue(s.opts.Store, secret.ID),
		})
	}
	return envFileView{
		Name:        name,
		Description: env.Description,
		HasContent:  modules.StackEnvContent(s.opts.Store, name) != "",
		Deployments: used,
		Secrets:     secrets,
	}
}

func (s *Server) deploymentViews(cfg modules.StacksConfig) []deploymentView {
	ids := slices.SortedFunc(maps.Keys(cfg.Deployments), func(a, b string) int {
		return strings.Compare(strings.ToLower(cfg.Deployments[a].Name), strings.ToLower(cfg.Deployments[b].Name))
	})
	out := make([]deploymentView, 0, len(ids))
	for _, id := range ids {
		out = append(out, s.deploymentView(cfg, id))
	}
	return out
}

func (s *Server) deploymentView(cfg modules.StacksConfig, id string) deploymentView {
	dep := cfg.Deployments[id]
	hostIDs := cfg.ResolveHostIDs(s.opts.Store, dep.Targets)
	if hostIDs == nil {
		hostIDs = []string{}
	}
	targets := dep.Targets
	if targets == nil {
		targets = []modules.StackTarget{}
	}
	envs := dep.EnvFiles
	if envs == nil {
		envs = []string{}
	}
	return deploymentView{
		ID:           id,
		Name:         dep.Name,
		Template:     dep.Template,
		TemplateName: cfg.Templates[dep.Template].Name,
		EnvFiles:     envs,
		Targets:      targets,
		HostIDs:      hostIDs,
		PullAlways:   dep.PullAlways,
	}
}

func (s *Server) createTemplate(r *http.Request) (int, any, error) {
	s.stackMu.Lock()
	defer s.stackMu.Unlock()
	var in templateInput
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return 0, nil, apperr.New(400, "name is required")
	}
	if len(in.Compose) > modules.StackComposeMax {
		return 0, nil, apperr.New(400, "compose file is too large (max %d KB)", modules.StackComposeMax/1024)
	}
	id := modules.Slugify(name)
	if id == "env" {
		return 0, nil, apperr.New(409, "\"env\" is a reserved template name")
	}
	upsert := map[string]string{}
	if in.Compose != "" {
		upsert[modules.StackComposePath(id)] = in.Compose
	}
	err := modules.SaveStacksWithFiles(s.opts.Store, func(cfg *modules.StacksConfig) error {
		if _, ok := cfg.Templates[id]; ok {
			return apperr.New(409, "a template with a similar name already exists")
		}
		cfg.Templates[id] = modules.Template{Name: name}
		return nil
	}, upsert, nil)
	if err != nil {
		return 0, nil, err
	}
	cfg, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	_ = s.opts.Store.Audit("container.template.create", name, id, "system")
	return http.StatusCreated, s.templateView(cfg, id), nil
}

func (s *Server) updateTemplate(r *http.Request) (int, any, error) {
	s.stackMu.Lock()
	defer s.stackMu.Unlock()
	id := r.PathValue("id")
	if !modules.ValidStackID(id) {
		return 0, nil, apperr.New(404, "template not found")
	}
	var in templateInput
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	if len(in.Compose) > modules.StackComposeMax {
		return 0, nil, apperr.New(400, "compose file is too large (max %d KB)", modules.StackComposeMax/1024)
	}
	upsert := map[string]string{}
	var remove []string
	if in.Compose == "" {
		remove = append(remove, modules.StackComposePath(id))
	} else {
		upsert[modules.StackComposePath(id)] = in.Compose
	}
	err := modules.SaveStacksWithFiles(s.opts.Store, func(cfg *modules.StacksConfig) error {
		current, ok := cfg.Templates[id]
		if !ok {
			return apperr.New(404, "template not found")
		}
		current.Name = strings.TrimSpace(in.Name)
		cfg.Templates[id] = current
		return nil
	}, upsert, remove)
	if err != nil {
		return 0, nil, err
	}
	cfg, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	_ = s.opts.Store.Audit("container.template.update", cfg.Templates[id].Name, id, "system")
	return http.StatusOK, s.templateView(cfg, id), nil
}

func (s *Server) deleteTemplate(r *http.Request) (int, any, error) {
	s.stackMu.Lock()
	defer s.stackMu.Unlock()
	id := r.PathValue("id")
	if !modules.ValidStackID(id) {
		return 0, nil, apperr.New(404, "template not found")
	}
	cfg, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	template, ok := cfg.Templates[id]
	if !ok {
		return 0, nil, apperr.New(404, "template not found")
	}
	for _, dep := range cfg.Deployments {
		if dep.Template == id {
			return 0, nil, apperr.New(409, "template is used by deployment %q", dep.Name)
		}
	}
	err = modules.SaveStacksWithFiles(s.opts.Store, func(cfg *modules.StacksConfig) error {
		delete(cfg.Templates, id)
		return nil
	}, nil, []string{modules.StackComposePath(id)})
	if err != nil {
		return 0, nil, err
	}
	_ = s.opts.Store.Audit("container.template.delete", template.Name, id, "system")
	return http.StatusOK, map[string]any{"ok": true}, nil
}

func (s *Server) createEnv(r *http.Request) (int, any, error) {
	s.stackMu.Lock()
	defer s.stackMu.Unlock()
	var in envInput
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return 0, nil, apperr.New(400, "name is required")
	}
	content := ""
	if in.Content != nil {
		content = *in.Content
	}
	if len(content) > modules.StackEnvMax {
		return 0, nil, apperr.New(400, "env file is too large (max %d KB)", modules.StackEnvMax/1024)
	}
	values := map[string]string{}
	secrets := make([]modules.EnvSecret, 0, len(in.Secrets))
	for _, item := range in.Secrets {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			id = modules.NewEnvSecretID()
		}
		if item.Value != nil {
			if err := validateEnvSecretValue(*item.Value); err != nil {
				return 0, nil, err
			}
			if *item.Value != "" {
				values[id] = *item.Value
			}
		}
		secrets = append(secrets, modules.EnvSecret{
			ID:          id,
			Name:        strings.TrimSpace(item.Name),
			Description: strings.TrimSpace(item.Description),
		})
	}
	upsert := map[string]string{}
	if content != "" {
		upsert[modules.SharedEnvPath(name)] = content
	}
	err := modules.SaveStacksWithFiles(s.opts.Store, func(cfg *modules.StacksConfig) error {
		if _, ok := cfg.EnvFiles[name]; ok {
			return apperr.New(409, "an env file named %q already exists", name)
		}
		cfg.EnvFiles[name] = modules.EnvFile{
			Name:        name,
			Description: strings.TrimSpace(in.Description),
			Secrets:     secrets,
		}
		return nil
	}, upsert, nil)
	if err != nil {
		return 0, nil, err
	}
	for id, value := range values {
		if err := modules.SaveEnvSecretValue(s.opts.Store, s.opts.Vault, id, value); err != nil {
			return 0, nil, apperr.New(500, "cannot store secret value")
		}
	}
	cfg, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	_ = s.opts.Store.Audit("container.env.create", name, "", "system")
	return http.StatusCreated, s.envFileView(cfg, name), nil
}

func (s *Server) getEnv(r *http.Request) (int, any, error) {
	name := r.PathValue("name")
	cfg, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	env, ok := cfg.EnvFiles[name]
	if !ok {
		return 0, nil, apperr.New(404, "env file not found")
	}
	return http.StatusOK, envFileDetail{
		envFileView: s.envFileView(cfg, name),
		Content:     modules.StackEnvContent(s.opts.Store, env.Name),
	}, nil
}

func (s *Server) updateEnv(r *http.Request) (int, any, error) {
	s.stackMu.Lock()
	defer s.stackMu.Unlock()
	oldName := r.PathValue("name")
	var in envInput
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	if in.Content != nil && len(*in.Content) > modules.StackEnvMax {
		return 0, nil, apperr.New(400, "env file is too large (max %d KB)", modules.StackEnvMax/1024)
	}
	cfg, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	env, ok := cfg.EnvFiles[oldName]
	if !ok {
		return 0, nil, apperr.New(404, "env file not found")
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = oldName
	}
	upsert := map[string]string{}
	if in.Content != nil {
		if *in.Content != "" {
			upsert[modules.SharedEnvPath(name)] = *in.Content
		}
	} else if name != oldName {
		if content := modules.StackEnvContent(s.opts.Store, oldName); content != "" {
			upsert[modules.SharedEnvPath(name)] = content
		}
	}
	removed := map[string]bool{}
	remove := []string{}
	addRemove := func(paths ...string) {
		for _, path := range paths {
			if _, keep := upsert[path]; keep || removed[path] {
				continue
			}
			removed[path] = true
			remove = append(remove, path)
		}
	}
	if name != oldName {
		addRemove(modules.SharedEnvPath(oldName))
	}
	if in.Content != nil && *in.Content == "" {
		addRemove(modules.SharedEnvPath(name))
	}

	// Reconcile secrets. A nil list keeps the existing metadata and values.
	secrets := env.Secrets
	saveValues := map[string]string{}
	deleteIDs := []string{}
	if in.Secrets != nil {
		existing := map[string]bool{}
		for _, secret := range env.Secrets {
			existing[secret.ID] = true
		}
		seen := map[string]bool{}
		secrets = make([]modules.EnvSecret, 0, len(in.Secrets))
		for _, item := range in.Secrets {
			id := strings.TrimSpace(item.ID)
			if id == "" {
				id = modules.NewEnvSecretID()
			}
			if seen[id] {
				return 0, nil, apperr.New(400, "duplicate secret id")
			}
			seen[id] = true
			if item.Clear {
				deleteIDs = append(deleteIDs, id)
			} else if item.Value != nil {
				if err := validateEnvSecretValue(*item.Value); err != nil {
					return 0, nil, err
				}
				if *item.Value != "" {
					saveValues[id] = *item.Value
				}
			}
			secrets = append(secrets, modules.EnvSecret{
				ID:          id,
				Name:        strings.TrimSpace(item.Name),
				Description: strings.TrimSpace(item.Description),
			})
		}
		for id := range existing {
			if !seen[id] {
				deleteIDs = append(deleteIDs, id)
			}
		}
	}

	err = modules.SaveStacksWithFiles(s.opts.Store, func(cfg *modules.StacksConfig) error {
		if _, ok := cfg.EnvFiles[oldName]; !ok {
			return apperr.New(404, "env file not found")
		}
		if name != oldName {
			if _, ok := cfg.EnvFiles[name]; ok {
				return apperr.New(409, "an env file named %q already exists", name)
			}
			delete(cfg.EnvFiles, oldName)
			for depID, dep := range cfg.Deployments {
				for i, ref := range dep.EnvFiles {
					if ref == oldName {
						dep.EnvFiles[i] = name
					}
				}
				cfg.Deployments[depID] = dep
			}
		}
		cfg.EnvFiles[name] = modules.EnvFile{
			Name:        name,
			Description: strings.TrimSpace(in.Description),
			Secrets:     secrets,
		}
		return nil
	}, upsert, remove)
	if err != nil {
		return 0, nil, err
	}
	for id, value := range saveValues {
		if err := modules.SaveEnvSecretValue(s.opts.Store, s.opts.Vault, id, value); err != nil {
			return 0, nil, apperr.New(500, "cannot store secret value")
		}
	}
	for _, id := range deleteIDs {
		_ = modules.DeleteEnvSecretValue(s.opts.Store, id)
	}
	cfg, err = modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	_ = s.opts.Store.Audit("container.env.update", name, oldName, "system")
	return http.StatusOK, s.envFileView(cfg, name), nil
}

func (s *Server) deleteEnv(r *http.Request) (int, any, error) {
	s.stackMu.Lock()
	defer s.stackMu.Unlock()
	name := r.PathValue("name")
	cfg, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	env, ok := cfg.EnvFiles[name]
	if !ok {
		return 0, nil, apperr.New(404, "env file not found")
	}
	remove := modules.EnvAttachmentPaths(s.opts.Store, name)
	err = modules.SaveStacksWithFiles(s.opts.Store, func(cfg *modules.StacksConfig) error {
		delete(cfg.EnvFiles, name)
		for depID, dep := range cfg.Deployments {
			kept := dep.EnvFiles[:0]
			for _, ref := range dep.EnvFiles {
				if ref != name {
					kept = append(kept, ref)
				}
			}
			dep.EnvFiles = kept
			cfg.Deployments[depID] = dep
		}
		return nil
	}, nil, remove)
	if err != nil {
		return 0, nil, err
	}
	for _, secret := range env.Secrets {
		_ = modules.DeleteEnvSecretValue(s.opts.Store, secret.ID)
	}
	_ = s.opts.Store.Audit("container.env.delete", env.Name, "", "system")
	return http.StatusOK, map[string]any{"ok": true}, nil
}

func (s *Server) createDeployment(r *http.Request) (int, any, error) {
	s.stackMu.Lock()
	defer s.stackMu.Unlock()
	var in deploymentInput
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return 0, nil, apperr.New(400, "name is required")
	}
	id := modules.Slugify(name)
	dep := modules.Deployment{
		Name:       name,
		Template:   strings.TrimSpace(in.Template),
		EnvFiles:   in.EnvFiles,
		Targets:    toStackTargets(in.Targets),
		PullAlways: in.PullAlways,
	}
	// Creating a deployment deploys it immediately, so refuse to save one that
	// could never run. Preflight reads attachments, so run it before the locked
	// config update instead of inside the store callback.
	current, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	current.Deployments[id] = dep
	if err := modules.PreflightDeployment(s.opts.Store, current, dep); err != nil {
		return 0, nil, err
	}
	err = modules.SaveStacksWithFiles(s.opts.Store, func(cfg *modules.StacksConfig) error {
		if _, ok := cfg.Deployments[id]; ok {
			return apperr.New(409, "a deployment with a similar name already exists")
		}
		cfg.Deployments[id] = dep
		return nil
	}, nil, nil)
	if err != nil {
		return 0, nil, err
	}
	cfg, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	_ = s.opts.Store.Audit("container.deployment.create", name, id, "system")
	return http.StatusCreated, s.deploymentView(cfg, id), nil
}

func (s *Server) updateDeployment(r *http.Request) (int, any, error) {
	s.stackMu.Lock()
	defer s.stackMu.Unlock()
	id := r.PathValue("id")
	if !modules.ValidStackID(id) {
		return 0, nil, apperr.New(404, "deployment not found")
	}
	var in deploymentInput
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	current, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	existing, ok := current.Deployments[id]
	if !ok {
		return 0, nil, apperr.New(404, "deployment not found")
	}
	updated := existing
	updated.Name = strings.TrimSpace(in.Name)
	updated.Template = strings.TrimSpace(in.Template)
	updated.EnvFiles = in.EnvFiles
	updated.Targets = toStackTargets(in.Targets)
	updated.PullAlways = in.PullAlways

	// Hosts that were targets before this update and are not targets after it.
	// The UI confirms the removal before it sets StopRemoved.
	var removed []string
	if in.StopRemoved {
		was := map[string]bool{}
		for _, hostID := range current.ResolveHostIDs(s.opts.Store, existing.Targets) {
			was[hostID] = true
		}
		for _, hostID := range current.ResolveHostIDs(s.opts.Store, updated.Targets) {
			delete(was, hostID)
		}
		removed = slices.Sorted(maps.Keys(was))
	}

	err = modules.SaveStacksWithFiles(s.opts.Store, func(cfg *modules.StacksConfig) error {
		if _, ok := cfg.Deployments[id]; !ok {
			return apperr.New(404, "deployment not found")
		}
		cfg.Deployments[id] = updated
		return nil
	}, nil, nil)
	if err != nil {
		return 0, nil, err
	}

	var stopResults []modules.StackHostResult
	if len(removed) > 0 {
		stopResults = modules.StopProjectOnHosts(&modules.Context{Store: s.opts.Store, Vault: s.opts.Vault}, id, removed)
		_ = s.opts.Store.Audit("container.deployment.targets.remove", updated.Name, id, "system")
	}
	cfg, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	_ = s.opts.Store.Audit("container.deployment.update", cfg.Deployments[id].Name, id, "system")
	view := s.deploymentView(cfg, id)
	view.RemovedHosts = removed
	view.StopResults = stopResults
	return http.StatusOK, view, nil
}

func (s *Server) deleteDeployment(r *http.Request) (int, any, error) {
	s.stackMu.Lock()
	defer s.stackMu.Unlock()
	id := r.PathValue("id")
	if !modules.ValidStackID(id) {
		return 0, nil, apperr.New(404, "deployment not found")
	}
	cfg, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	dep, ok := cfg.Deployments[id]
	if !ok {
		return 0, nil, apperr.New(404, "deployment not found")
	}
	hostIDs := cfg.ResolveHostIDs(s.opts.Store, dep.Targets)
	err = modules.SaveStacksWithFiles(s.opts.Store, func(cfg *modules.StacksConfig) error {
		delete(cfg.Deployments, id)
		return nil
	}, nil, nil)
	if err != nil {
		return 0, nil, err
	}
	_ = s.opts.Store.Audit("container.deployment.delete", dep.Name, id, "system")
	// Deleting must not wait on unreachable hosts. The definition is gone now;
	// remote cleanup is best effort and runs in the background.
	go func() {
		ctx := &modules.Context{Store: s.opts.Store, Vault: s.opts.Vault}
		for _, res := range modules.CleanupDeletedProject(ctx, id, hostIDs) {
			if !res.OK {
				log.Printf("stack cleanup %s on %s failed: %s", id, res.HostName, res.Error)
			}
		}
		_ = s.opts.Store.Audit("container.deployment.cleanup", dep.Name, id, "system")
	}()
	return http.StatusOK, map[string]any{"ok": true}, nil
}

func validateEnvSecretValue(value string) error {
	if len(value) > modules.EnvSecretValueMax {
		return apperr.New(400, "secret value is too large (max %d KB)", modules.EnvSecretValueMax/1024)
	}
	if strings.ContainsAny(value, "\r\n") {
		return apperr.New(400, "secret value must be a single line")
	}
	return nil
}
