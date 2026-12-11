package server

import (
	"maps"
	"net/http"
	"slices"
	"strings"

	"homelab/internal/apperr"
	"homelab/internal/modules"
)

type stackTargetInput struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

type stackInput struct {
	Name    string             `json:"name"`
	Compose string             `json:"compose"`
	Targets []stackTargetInput `json:"targets"`
}

type stackEnvInput struct {
	Label   string             `json:"label"`
	Targets []stackTargetInput `json:"targets"`
	Content *string            `json:"content"`
}

type stackVarInput struct {
	Name        string             `json:"name"`
	Description string             `json:"description"`
	Value       *string            `json:"value"`
	Targets     []stackTargetInput `json:"targets"`
	Stacks      []string           `json:"stacks"`
}

type stackSettingsInput struct {
	RemoteDir string            `json:"remoteDir"`
	HostDirs  map[string]string `json:"hostDirs"`
}

type stackView struct {
	ID       string                `json:"id"`
	Name     string                `json:"name"`
	Compose  string                `json:"compose"`
	EnvFiles []stackEnvView        `json:"envFiles"`
	Targets  []modules.StackTarget `json:"targets"`
	HostIDs  []string              `json:"hostIds"`
}

type stackEnvView struct {
	Name       string                `json:"name"`
	Label      string                `json:"label,omitempty"`
	Targets    []modules.StackTarget `json:"targets"`
	HostIDs    []string              `json:"hostIds"`
	HasContent bool                  `json:"hasContent"`
}

type stackVarView struct {
	ID          string                `json:"id"`
	Name        string                `json:"name"`
	Description string                `json:"description,omitempty"`
	Targets     []modules.StackTarget `json:"targets"`
	HostIDs     []string              `json:"hostIds"`
	Stacks      []string              `json:"stacks"`
	HasValue    bool                  `json:"hasValue"`
}

type stackEnvDetail struct {
	stackEnvView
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
	stacks, vars := s.stackViews(cfg)
	return http.StatusOK, map[string]any{
		"stacks":    stacks,
		"variables": vars,
		"remoteDir": cfg.DefaultRemoteDir(),
		"hostDirs":  cfg.HostDirs,
	}, nil
}

func (s *Server) updateStackSettings(r *http.Request) (int, any, error) {
	s.stackMu.Lock()
	defer s.stackMu.Unlock()
	var in stackSettingsInput
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	err := modules.SaveStacksWithFiles(s.opts.Store, func(cfg *modules.StacksConfig) error {
		cfg.RemoteDir = strings.TrimSpace(in.RemoteDir)
		cfg.HostDirs = in.HostDirs
		return nil
	}, nil, nil)
	if err != nil {
		return 0, nil, err
	}
	cfg, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	_ = s.opts.Store.Audit("stack.settings", "remote location", cfg.DefaultRemoteDir(), "system")
	return http.StatusOK, map[string]any{"remoteDir": cfg.DefaultRemoteDir(), "hostDirs": cfg.HostDirs}, nil
}

func (s *Server) stackViews(cfg modules.StacksConfig) ([]stackView, []stackVarView) {
	stackIDs := slices.SortedFunc(maps.Keys(cfg.Stacks), func(a, b string) int {
		return strings.Compare(strings.ToLower(cfg.Stacks[a].Name), strings.ToLower(cfg.Stacks[b].Name))
	})
	stacks := make([]stackView, 0, len(stackIDs))
	for _, id := range stackIDs {
		stacks = append(stacks, s.stackView(cfg, id))
	}

	varIDs := slices.SortedFunc(maps.Keys(cfg.Variables), func(a, b string) int {
		return strings.Compare(strings.ToLower(cfg.Variables[a].Name), strings.ToLower(cfg.Variables[b].Name))
	})
	vars := make([]stackVarView, 0, len(varIDs))
	for _, id := range varIDs {
		vars = append(vars, s.stackVarView(cfg, id))
	}
	return stacks, vars
}

func (s *Server) stackView(cfg modules.StacksConfig, id string) stackView {
	stack := cfg.Stacks[id]
	hostIDs := cfg.ResolveHostIDs(s.opts.Store, stack.Targets)
	if hostIDs == nil {
		hostIDs = []string{}
	}
	targets := stack.Targets
	if targets == nil {
		targets = []modules.StackTarget{}
	}
	return stackView{
		ID:       id,
		Name:     stack.Name,
		Compose:  modules.StackCompose(s.opts.Store, id),
		EnvFiles: s.stackEnvViews(cfg, id, stack.EnvFiles),
		Targets:  targets,
		HostIDs:  hostIDs,
	}
}

func (s *Server) stackEnvViews(cfg modules.StacksConfig, stackID string, envs []modules.StackEnv) []stackEnvView {
	out := make([]stackEnvView, 0, len(envs))
	for _, env := range envs {
		out = append(out, s.stackEnvView(cfg, stackID, env))
	}
	return out
}

func (s *Server) stackEnvView(cfg modules.StacksConfig, stackID string, env modules.StackEnv) stackEnvView {
	hostIDs := cfg.ResolveHostIDs(s.opts.Store, env.Targets)
	if hostIDs == nil {
		hostIDs = []string{}
	}
	targets := env.Targets
	if targets == nil {
		targets = []modules.StackTarget{}
	}
	return stackEnvView{
		Name:       env.Name,
		Label:      env.Label,
		Targets:    targets,
		HostIDs:    hostIDs,
		HasContent: modules.StackEnvContent(s.opts.Store, stackID, env.Name) != "",
	}
}

func findStackEnv(stack modules.Stack, name string) (modules.StackEnv, bool) {
	for _, env := range stack.EnvFiles {
		if env.Name == name {
			return env, true
		}
	}
	return modules.StackEnv{}, false
}

func (s *Server) stackVarView(cfg modules.StacksConfig, id string) stackVarView {
	variable := cfg.Variables[id]
	hostIDs := cfg.ResolveHostIDs(s.opts.Store, variable.Targets)
	if len(variable.Targets) == 0 {
		hostIDs = []string{}
		for _, h := range s.opts.Store.ListHosts() {
			hostIDs = append(hostIDs, h.ID)
		}
	}
	if hostIDs == nil {
		hostIDs = []string{}
	}
	targets := variable.Targets
	if targets == nil {
		targets = []modules.StackTarget{}
	}
	stacks := variable.Stacks
	if stacks == nil {
		stacks = []string{}
	}
	return stackVarView{
		ID:          id,
		Name:        variable.Name,
		Description: variable.Description,
		Targets:     targets,
		HostIDs:     hostIDs,
		Stacks:      stacks,
		HasValue:    modules.HasStackVariableValue(s.opts.Store, id),
	}
}

func (s *Server) createStack(r *http.Request) (int, any, error) {
	s.stackMu.Lock()
	defer s.stackMu.Unlock()
	var in stackInput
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
	upsert := map[string]string{}
	if in.Compose != "" {
		upsert[modules.StackComposePath(id)] = in.Compose
	}
	err := modules.SaveStacksWithFiles(s.opts.Store, func(cfg *modules.StacksConfig) error {
		if _, ok := cfg.Stacks[id]; ok {
			return apperr.New(409, "a stack with a similar name already exists")
		}
		cfg.Stacks[id] = modules.Stack{
			Name:    name,
			Targets: toStackTargets(in.Targets),
		}
		return nil
	}, upsert, nil)
	if err != nil {
		return 0, nil, err
	}
	cfg, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	_ = s.opts.Store.Audit("stack.create", name, id, "system")
	return http.StatusCreated, s.stackView(cfg, id), nil
}

func (s *Server) updateStack(r *http.Request) (int, any, error) {
	s.stackMu.Lock()
	defer s.stackMu.Unlock()
	id := r.PathValue("id")
	if !modules.ValidStackID(id) {
		return 0, nil, apperr.New(404, "stack not found")
	}
	var in stackInput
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
		current, ok := cfg.Stacks[id]
		if !ok {
			return apperr.New(404, "stack not found")
		}
		current.Name = strings.TrimSpace(in.Name)
		current.Targets = toStackTargets(in.Targets)
		cfg.Stacks[id] = current
		return nil
	}, upsert, remove)
	if err != nil {
		return 0, nil, err
	}
	cfg, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	_ = s.opts.Store.Audit("stack.update", cfg.Stacks[id].Name, id, "system")
	return http.StatusOK, s.stackView(cfg, id), nil
}

func (s *Server) deleteStack(r *http.Request) (int, any, error) {
	s.stackMu.Lock()
	defer s.stackMu.Unlock()
	id := r.PathValue("id")
	if !modules.ValidStackID(id) {
		return 0, nil, apperr.New(404, "stack not found")
	}
	cfg, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	stack, ok := cfg.Stacks[id]
	if !ok {
		return 0, nil, apperr.New(404, "stack not found")
	}
	remove := []string{modules.StackComposePath(id)}
	for path := range s.opts.Store.AttachmentFiles() {
		if strings.HasPrefix(path, "stacks/"+id+"/") {
			remove = append(remove, path)
		}
	}
	err = modules.SaveStacksWithFiles(s.opts.Store, func(cfg *modules.StacksConfig) error {
		delete(cfg.Stacks, id)
		return nil
	}, nil, remove)
	if err != nil {
		return 0, nil, err
	}
	_ = s.opts.Store.Audit("stack.delete", stack.Name, id, "system")
	return http.StatusOK, map[string]any{"ok": true}, nil
}

func (s *Server) createStackEnv(r *http.Request) (int, any, error) {
	s.stackMu.Lock()
	defer s.stackMu.Unlock()
	stackID := r.PathValue("id")
	if !modules.ValidStackID(stackID) {
		return 0, nil, apperr.New(404, "stack not found")
	}
	var in stackEnvInput
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	label := strings.TrimSpace(in.Label)
	if label == "" {
		return 0, nil, apperr.New(400, "name is required")
	}
	targets := toStackTargets(in.Targets)
	names := modules.HostNames(s.opts.Store)
	name := modules.EnvFileName(label, targets, func(hostID string) string { return names[hostID] })
	content := ""
	if in.Content != nil {
		content = *in.Content
	}
	if len(content) > modules.StackEnvMax {
		return 0, nil, apperr.New(400, "env file is too large (max %d KB)", modules.StackEnvMax/1024)
	}
	cfg, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	stack, ok := cfg.Stacks[stackID]
	if !ok {
		return 0, nil, apperr.New(404, "stack not found")
	}
	for _, existing := range stack.EnvFiles {
		if strings.EqualFold(existing.Name, name) {
			return 0, nil, apperr.New(409, "an env file named %q already exists", name)
		}
	}
	env := modules.StackEnv{Name: name, Label: label, Targets: targets}
	upsert := map[string]string{}
	if content != "" {
		upsert[modules.StackEnvPath(stackID, name)] = content
	}
	err = modules.SaveStacksWithFiles(s.opts.Store, func(cfg *modules.StacksConfig) error {
		current, ok := cfg.Stacks[stackID]
		if !ok {
			return apperr.New(404, "stack not found")
		}
		current.EnvFiles = append(current.EnvFiles, env)
		cfg.Stacks[stackID] = current
		return nil
	}, upsert, nil)
	if err != nil {
		return 0, nil, err
	}
	_ = s.opts.Store.Audit("stack.env.create", name, stackID, "system")
	return http.StatusCreated, s.stackEnvView(cfg, stackID, env), nil
}

func (s *Server) getStackEnv(r *http.Request) (int, any, error) {
	stackID := r.PathValue("id")
	name := r.PathValue("name")
	if !modules.ValidStackID(stackID) {
		return 0, nil, apperr.New(404, "stack not found")
	}
	cfg, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	stack, ok := cfg.Stacks[stackID]
	if !ok {
		return 0, nil, apperr.New(404, "stack not found")
	}
	env, ok := findStackEnv(stack, name)
	if !ok {
		return 0, nil, apperr.New(404, "env file not found")
	}
	return http.StatusOK, stackEnvDetail{
		stackEnvView: s.stackEnvView(cfg, stackID, env),
		Content:      modules.StackEnvContent(s.opts.Store, stackID, env.Name),
	}, nil
}

func (s *Server) updateStackEnv(r *http.Request) (int, any, error) {
	s.stackMu.Lock()
	defer s.stackMu.Unlock()
	stackID := r.PathValue("id")
	oldName := r.PathValue("name")
	if !modules.ValidStackID(stackID) {
		return 0, nil, apperr.New(404, "stack not found")
	}
	var in stackEnvInput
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
	stack, ok := cfg.Stacks[stackID]
	if !ok {
		return 0, nil, apperr.New(404, "stack not found")
	}
	env, ok := findStackEnv(stack, oldName)
	if !ok {
		return 0, nil, apperr.New(404, "env file not found")
	}
	label := strings.TrimSpace(in.Label)
	if label == "" {
		label = env.Label
	}
	if label == "" {
		label = strings.TrimSuffix(env.Name, ".env")
	}
	targets := toStackTargets(in.Targets)
	names := modules.HostNames(s.opts.Store)
	name := modules.EnvFileName(label, targets, func(hostID string) string { return names[hostID] })
	for _, other := range stack.EnvFiles {
		if other.Name != oldName && strings.EqualFold(other.Name, name) {
			return 0, nil, apperr.New(409, "an env file named %q already exists", name)
		}
	}
	oldPath := modules.StackEnvPath(stackID, env.Name)
	newPath := modules.StackEnvPath(stackID, name)
	upsert := map[string]string{}
	var remove []string
	if in.Content != nil {
		if *in.Content == "" {
			remove = append(remove, newPath)
		} else {
			upsert[newPath] = *in.Content
		}
	} else if name != env.Name {
		if content, ok := s.opts.Store.Attachment(oldPath); ok {
			upsert[newPath] = content
		}
	}
	if name != env.Name {
		remove = append(remove, oldPath)
	}
	updated := modules.StackEnv{Name: name, Label: label, Targets: targets}
	err = modules.SaveStacksWithFiles(s.opts.Store, func(cfg *modules.StacksConfig) error {
		current, ok := cfg.Stacks[stackID]
		if !ok {
			return apperr.New(404, "stack not found")
		}
		found := false
		for i, existing := range current.EnvFiles {
			if existing.Name == oldName {
				current.EnvFiles[i] = updated
				found = true
				break
			}
		}
		if !found {
			return apperr.New(404, "env file not found")
		}
		cfg.Stacks[stackID] = current
		return nil
	}, upsert, remove)
	if err != nil {
		return 0, nil, err
	}
	_ = s.opts.Store.Audit("stack.env.update", name, stackID, "system")
	return http.StatusOK, s.stackEnvView(cfg, stackID, updated), nil
}

func (s *Server) deleteStackEnv(r *http.Request) (int, any, error) {
	s.stackMu.Lock()
	defer s.stackMu.Unlock()
	stackID := r.PathValue("id")
	name := r.PathValue("name")
	if !modules.ValidStackID(stackID) {
		return 0, nil, apperr.New(404, "stack not found")
	}
	cfg, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	stack, ok := cfg.Stacks[stackID]
	if !ok {
		return 0, nil, apperr.New(404, "stack not found")
	}
	env, ok := findStackEnv(stack, name)
	if !ok {
		return 0, nil, apperr.New(404, "env file not found")
	}
	err = modules.SaveStacksWithFiles(s.opts.Store, func(cfg *modules.StacksConfig) error {
		current, ok := cfg.Stacks[stackID]
		if !ok {
			return apperr.New(404, "stack not found")
		}
		kept := current.EnvFiles[:0]
		found := false
		for _, existing := range current.EnvFiles {
			if existing.Name == name {
				found = true
				continue
			}
			kept = append(kept, existing)
		}
		if !found {
			return apperr.New(404, "env file not found")
		}
		current.EnvFiles = kept
		cfg.Stacks[stackID] = current
		return nil
	}, nil, []string{modules.StackEnvPath(stackID, env.Name)})
	if err != nil {
		return 0, nil, err
	}
	_ = s.opts.Store.Audit("stack.env.delete", name, stackID, "system")
	return http.StatusOK, map[string]any{"ok": true}, nil
}

func (s *Server) listStackVars(*http.Request) (int, any, error) {
	cfg, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	_, vars := s.stackViews(cfg)
	return http.StatusOK, map[string]any{"variables": vars}, nil
}

func (s *Server) createStackVar(r *http.Request) (int, any, error) {
	s.stackMu.Lock()
	defer s.stackMu.Unlock()
	var in stackVarInput
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return 0, nil, apperr.New(400, "name is required")
	}
	if in.Value != nil {
		if err := validateStackVarValue(*in.Value); err != nil {
			return 0, nil, err
		}
	}
	id := modules.Slugify(name)
	cfg, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	if _, ok := cfg.Variables[id]; ok {
		return 0, nil, apperr.New(409, "a variable with a similar name already exists")
	}
	cfg.Variables[id] = modules.StackVariable{Name: name, Description: strings.TrimSpace(in.Description), Targets: toStackTargets(in.Targets), Stacks: in.Stacks}
	if err := modules.SaveStacks(s.opts.Store, cfg); err != nil {
		return 0, nil, err
	}
	if in.Value != nil {
		if err := modules.SaveStackVariableValue(s.opts.Store, s.opts.Vault, id, *in.Value); err != nil {
			return 0, nil, apperr.New(500, "cannot store variable value")
		}
	}
	_ = s.opts.Store.Audit("stack.var.create", name, id, "system")
	return http.StatusCreated, s.stackVarView(cfg, id), nil
}

func (s *Server) updateStackVar(r *http.Request) (int, any, error) {
	s.stackMu.Lock()
	defer s.stackMu.Unlock()
	id := r.PathValue("id")
	if !modules.ValidStackID(id) {
		return 0, nil, apperr.New(404, "variable not found")
	}
	var in stackVarInput
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	if in.Value != nil {
		if err := validateStackVarValue(*in.Value); err != nil {
			return 0, nil, err
		}
	}
	cfg, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	if _, ok := cfg.Variables[id]; !ok {
		return 0, nil, apperr.New(404, "variable not found")
	}
	cfg.Variables[id] = modules.StackVariable{Name: strings.TrimSpace(in.Name), Description: strings.TrimSpace(in.Description), Targets: toStackTargets(in.Targets), Stacks: in.Stacks}
	if err := modules.SaveStacks(s.opts.Store, cfg); err != nil {
		return 0, nil, err
	}
	if in.Value != nil {
		if err := modules.SaveStackVariableValue(s.opts.Store, s.opts.Vault, id, *in.Value); err != nil {
			return 0, nil, apperr.New(500, "cannot store variable value")
		}
	}
	action := "stack.var.update"
	if in.Value != nil && *in.Value == "" {
		action = "stack.var.clear"
	}
	_ = s.opts.Store.Audit(action, cfg.Variables[id].Name, id, "system")
	return http.StatusOK, s.stackVarView(cfg, id), nil
}

func (s *Server) deleteStackVar(r *http.Request) (int, any, error) {
	s.stackMu.Lock()
	defer s.stackMu.Unlock()
	id := r.PathValue("id")
	if !modules.ValidStackID(id) {
		return 0, nil, apperr.New(404, "variable not found")
	}
	cfg, err := modules.LoadStacks(s.opts.Store)
	if err != nil {
		return 0, nil, apperr.New(500, "stack config: %v", err)
	}
	variable, ok := cfg.Variables[id]
	if !ok {
		return 0, nil, apperr.New(404, "variable not found")
	}
	delete(cfg.Variables, id)
	if err := modules.SaveStacks(s.opts.Store, cfg); err != nil {
		return 0, nil, err
	}
	_ = modules.DeleteStackVariableValue(s.opts.Store, id)
	_ = s.opts.Store.Audit("stack.var.delete", variable.Name, id, "system")
	return http.StatusOK, map[string]any{"ok": true}, nil
}

func validateStackVarValue(value string) error {
	if len(value) > modules.StackVarValueMax {
		return apperr.New(400, "variable value is too large (max %d KB)", modules.StackVarValueMax/1024)
	}
	if strings.ContainsAny(value, "\r\n") {
		return apperr.New(400, "variable value must be a single line")
	}
	return nil
}
