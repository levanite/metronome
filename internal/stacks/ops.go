package stacks

import (
	"log"
	"maps"
	"slices"

	"metronome/internal/apperr"
	"metronome/internal/modules"
)

type TemplateInput struct {
	Name    string
	Compose string
}

type EnvSecretInput struct {
	ID          string
	Name        string
	Description string
	Value       *string
	Clear       bool
}

type EnvInput struct {
	Name        string
	Description string
	Content     *string
	Secrets     []EnvSecretInput
}

type DeploymentInput struct {
	Name        string
	Template    string
	EnvFiles    []string
	Targets     []modules.StackTarget
	PullAlways  bool
	StopRemoved bool
}

func (o *Ops) CreateTemplate(in TemplateInput) (TemplateView, error) {
	o.mu.Lock()
	defer o.mu.Unlock()

	id := modules.Slugify(in.Name)
	if id == "env" {
		return TemplateView{}, apperr.New(409, "\"env\" is a reserved template name")
	}
	upsert := map[string]string{}
	if in.Compose != "" {
		upsert[modules.StackComposePath(id)] = in.Compose
	}
	err := modules.SaveStacksWithFiles(o.Store, func(cfg *modules.StacksConfig) error {
		if _, ok := cfg.Templates[id]; ok {
			return apperr.New(409, "a template with a similar name already exists")
		}
		cfg.Templates[id] = modules.Template{Name: in.Name}
		return nil
	}, upsert, nil)
	if err != nil {
		return TemplateView{}, err
	}
	cfg, err := modules.LoadStacks(o.Store)
	if err != nil {
		return TemplateView{}, apperr.New(500, "stack config: %v", err)
	}
	_ = o.Store.Audit("container.template.create", in.Name, id, "system")
	return o.templateView(cfg, id), nil
}

func (o *Ops) UpdateTemplate(id string, in TemplateInput) (TemplateView, error) {
	o.mu.Lock()
	defer o.mu.Unlock()

	if !modules.ValidStackID(id) {
		return TemplateView{}, apperr.New(404, "template not found")
	}
	upsert := map[string]string{}
	var remove []string
	if in.Compose == "" {
		remove = append(remove, modules.StackComposePath(id))
	} else {
		upsert[modules.StackComposePath(id)] = in.Compose
	}
	err := modules.SaveStacksWithFiles(o.Store, func(cfg *modules.StacksConfig) error {
		current, ok := cfg.Templates[id]
		if !ok {
			return apperr.New(404, "template not found")
		}
		current.Name = in.Name
		cfg.Templates[id] = current
		return nil
	}, upsert, remove)
	if err != nil {
		return TemplateView{}, err
	}
	cfg, err := modules.LoadStacks(o.Store)
	if err != nil {
		return TemplateView{}, apperr.New(500, "stack config: %v", err)
	}
	_ = o.Store.Audit("container.template.update", cfg.Templates[id].Name, id, "system")
	return o.templateView(cfg, id), nil
}

func (o *Ops) DeleteTemplate(id string) error {
	o.mu.Lock()
	defer o.mu.Unlock()

	if !modules.ValidStackID(id) {
		return apperr.New(404, "template not found")
	}
	cfg, err := modules.LoadStacks(o.Store)
	if err != nil {
		return apperr.New(500, "stack config: %v", err)
	}
	template, ok := cfg.Templates[id]
	if !ok {
		return apperr.New(404, "template not found")
	}
	for _, dep := range cfg.Deployments {
		if dep.Template == id {
			return apperr.New(409, "template is used by deployment %q", dep.Name)
		}
	}
	err = modules.SaveStacksWithFiles(o.Store, func(cfg *modules.StacksConfig) error {
		delete(cfg.Templates, id)
		return nil
	}, nil, []string{modules.StackComposePath(id)})
	if err != nil {
		return err
	}
	_ = o.Store.Audit("container.template.delete", template.Name, id, "system")
	return nil
}

func (o *Ops) CreateEnv(in EnvInput) (EnvFileView, error) {
	o.mu.Lock()
	defer o.mu.Unlock()

	content := ""
	if in.Content != nil {
		content = *in.Content
	}
	values := map[string]string{}
	secrets := make([]modules.EnvSecret, 0, len(in.Secrets))
	for _, item := range in.Secrets {
		if item.Value != nil && *item.Value != "" {
			values[item.ID] = *item.Value
		}
		secrets = append(secrets, modules.EnvSecret{
			ID:          item.ID,
			Name:        item.Name,
			Description: item.Description,
		})
	}
	upsert := map[string]string{}
	if content != "" {
		upsert[modules.SharedEnvPath(in.Name)] = content
	}
	err := modules.SaveStacksWithFiles(o.Store, func(cfg *modules.StacksConfig) error {
		if _, ok := cfg.EnvFiles[in.Name]; ok {
			return apperr.New(409, "an env file named %q already exists", in.Name)
		}
		cfg.EnvFiles[in.Name] = modules.EnvFile{
			Name:        in.Name,
			Description: in.Description,
			Secrets:     secrets,
		}
		return nil
	}, upsert, nil)
	if err != nil {
		return EnvFileView{}, err
	}
	for id, value := range values {
		if err := modules.SaveEnvSecretValue(o.Store, o.Vault, id, value); err != nil {
			return EnvFileView{}, apperr.New(500, "cannot store secret value")
		}
	}
	cfg, err := modules.LoadStacks(o.Store)
	if err != nil {
		return EnvFileView{}, apperr.New(500, "stack config: %v", err)
	}
	_ = o.Store.Audit("container.env.create", in.Name, "", "system")
	return o.envFileView(cfg, in.Name), nil
}

func (o *Ops) UpdateEnv(oldName string, in EnvInput) (EnvFileView, error) {
	o.mu.Lock()
	defer o.mu.Unlock()

	cfg, err := modules.LoadStacks(o.Store)
	if err != nil {
		return EnvFileView{}, apperr.New(500, "stack config: %v", err)
	}
	env, ok := cfg.EnvFiles[oldName]
	if !ok {
		return EnvFileView{}, apperr.New(404, "env file not found")
	}
	name := in.Name
	if name == "" {
		name = oldName
	}
	upsert := map[string]string{}
	if in.Content != nil {
		if *in.Content != "" {
			upsert[modules.SharedEnvPath(name)] = *in.Content
		}
	} else if name != oldName {
		if content := modules.StackEnvContent(o.Store, oldName); content != "" {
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
			seen[item.ID] = true
			if item.Clear {
				deleteIDs = append(deleteIDs, item.ID)
			} else if item.Value != nil && *item.Value != "" {
				saveValues[item.ID] = *item.Value
			}
			secrets = append(secrets, modules.EnvSecret{
				ID:          item.ID,
				Name:        item.Name,
				Description: item.Description,
			})
		}
		for id := range existing {
			if !seen[id] {
				deleteIDs = append(deleteIDs, id)
			}
		}
	}

	err = modules.SaveStacksWithFiles(o.Store, func(cfg *modules.StacksConfig) error {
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
			Description: in.Description,
			Secrets:     secrets,
		}
		return nil
	}, upsert, remove)
	if err != nil {
		return EnvFileView{}, err
	}
	for id, value := range saveValues {
		if err := modules.SaveEnvSecretValue(o.Store, o.Vault, id, value); err != nil {
			return EnvFileView{}, apperr.New(500, "cannot store secret value")
		}
	}
	for _, id := range deleteIDs {
		_ = modules.DeleteEnvSecretValue(o.Store, id)
	}
	cfg, err = modules.LoadStacks(o.Store)
	if err != nil {
		return EnvFileView{}, apperr.New(500, "stack config: %v", err)
	}
	_ = o.Store.Audit("container.env.update", name, oldName, "system")
	return o.envFileView(cfg, name), nil
}

func (o *Ops) DeleteEnv(name string) error {
	o.mu.Lock()
	defer o.mu.Unlock()

	cfg, err := modules.LoadStacks(o.Store)
	if err != nil {
		return apperr.New(500, "stack config: %v", err)
	}
	env, ok := cfg.EnvFiles[name]
	if !ok {
		return apperr.New(404, "env file not found")
	}
	remove := modules.EnvAttachmentPaths(o.Store, name)
	err = modules.SaveStacksWithFiles(o.Store, func(cfg *modules.StacksConfig) error {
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
		return err
	}
	for _, secret := range env.Secrets {
		_ = modules.DeleteEnvSecretValue(o.Store, secret.ID)
	}
	_ = o.Store.Audit("container.env.delete", env.Name, "", "system")
	return nil
}

func (o *Ops) CreateDeployment(in DeploymentInput) (DeploymentView, error) {
	o.mu.Lock()
	defer o.mu.Unlock()

	id := modules.Slugify(in.Name)
	dep := modules.Deployment{
		Name:       in.Name,
		Template:   in.Template,
		EnvFiles:   in.EnvFiles,
		Targets:    in.Targets,
		PullAlways: in.PullAlways,
	}
	// Creating a deployment deploys it immediately, so refuse to save one that
	// could never run. Preflight reads attachments, so run it before the locked
	// config update instead of inside the store callback.
	current, err := modules.LoadStacks(o.Store)
	if err != nil {
		return DeploymentView{}, apperr.New(500, "stack config: %v", err)
	}
	current.Deployments[id] = dep
	if err := modules.PreflightDeployment(o.Store, current, dep); err != nil {
		return DeploymentView{}, err
	}
	err = modules.SaveStacksWithFiles(o.Store, func(cfg *modules.StacksConfig) error {
		if _, ok := cfg.Deployments[id]; ok {
			return apperr.New(409, "a deployment with a similar name already exists")
		}
		cfg.Deployments[id] = dep
		return nil
	}, nil, nil)
	if err != nil {
		return DeploymentView{}, err
	}
	cfg, err := modules.LoadStacks(o.Store)
	if err != nil {
		return DeploymentView{}, apperr.New(500, "stack config: %v", err)
	}
	_ = o.Store.Audit("container.deployment.create", in.Name, id, "system")
	return o.deploymentView(cfg, id), nil
}

func (o *Ops) UpdateDeployment(id string, in DeploymentInput) (DeploymentView, error) {
	o.mu.Lock()
	defer o.mu.Unlock()

	if !modules.ValidStackID(id) {
		return DeploymentView{}, apperr.New(404, "deployment not found")
	}
	current, err := modules.LoadStacks(o.Store)
	if err != nil {
		return DeploymentView{}, apperr.New(500, "stack config: %v", err)
	}
	existing, ok := current.Deployments[id]
	if !ok {
		return DeploymentView{}, apperr.New(404, "deployment not found")
	}
	updated := existing
	updated.Name = in.Name
	updated.Template = in.Template
	updated.EnvFiles = in.EnvFiles
	updated.Targets = in.Targets
	updated.PullAlways = in.PullAlways

	// Hosts that were targets before this update and are not targets after it.
	// The UI confirms the removal before it sets StopRemoved.
	var removed []string
	if in.StopRemoved {
		was := map[string]bool{}
		for _, hostID := range current.ResolveHostIDs(o.Store, existing.Targets) {
			was[hostID] = true
		}
		for _, hostID := range current.ResolveHostIDs(o.Store, updated.Targets) {
			delete(was, hostID)
		}
		removed = slices.Sorted(maps.Keys(was))
	}

	err = modules.SaveStacksWithFiles(o.Store, func(cfg *modules.StacksConfig) error {
		if _, ok := cfg.Deployments[id]; !ok {
			return apperr.New(404, "deployment not found")
		}
		cfg.Deployments[id] = updated
		return nil
	}, nil, nil)
	if err != nil {
		return DeploymentView{}, err
	}

	var stopResults []modules.StackHostResult
	if len(removed) > 0 {
		stopResults = modules.StopProjectOnHosts(o.ctx(), id, removed)
		_ = o.Store.Audit("container.deployment.targets.remove", updated.Name, id, "system")
	}
	cfg, err := modules.LoadStacks(o.Store)
	if err != nil {
		return DeploymentView{}, apperr.New(500, "stack config: %v", err)
	}
	_ = o.Store.Audit("container.deployment.update", cfg.Deployments[id].Name, id, "system")
	view := o.deploymentView(cfg, id)
	view.RemovedHosts = removed
	view.StopResults = stopResults
	return view, nil
}

func (o *Ops) DeleteDeployment(id string) error {
	o.mu.Lock()
	defer o.mu.Unlock()

	if !modules.ValidStackID(id) {
		return apperr.New(404, "deployment not found")
	}
	cfg, err := modules.LoadStacks(o.Store)
	if err != nil {
		return apperr.New(500, "stack config: %v", err)
	}
	dep, ok := cfg.Deployments[id]
	if !ok {
		return apperr.New(404, "deployment not found")
	}
	hostIDs := cfg.ResolveHostIDs(o.Store, dep.Targets)
	err = modules.SaveStacksWithFiles(o.Store, func(cfg *modules.StacksConfig) error {
		delete(cfg.Deployments, id)
		return nil
	}, nil, nil)
	if err != nil {
		return err
	}
	_ = o.Store.Audit("container.deployment.delete", dep.Name, id, "system")
	// Deleting must not wait on unreachable hosts. The definition is gone now;
	// remote cleanup is best effort and runs in the background.
	store := o.Store
	vault := o.Vault
	go func() {
		ctx := &modules.Context{Store: store, Vault: vault}
		for _, res := range modules.CleanupDeletedProject(ctx, id, hostIDs) {
			if !res.OK {
				log.Printf("stack cleanup %s on %s failed: %s", id, res.HostName, res.Error)
			}
		}
		_ = store.Audit("container.deployment.cleanup", dep.Name, id, "system")
	}()
	return nil
}
