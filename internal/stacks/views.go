package stacks

import (
	"maps"
	"slices"
	"strings"
	"sync"

	"metronome/internal/apperr"
	"metronome/internal/modules"
	"metronome/internal/store"
	"metronome/internal/vault"
)

// Ops owns stack definitions and container resources: parsing input is the
// server's job, persistence and SSH work stays in modules.
type Ops struct {
	Store *store.Store
	Vault *vault.Vault

	mu sync.Mutex
}

func New(st *store.Store, v *vault.Vault) *Ops {
	return &Ops{Store: st, Vault: v}
}

type View struct {
	Templates   []TemplateView   `json:"templates"`
	EnvFiles    []EnvFileView    `json:"envFiles"`
	Deployments []DeploymentView `json:"deployments"`
}

type TemplateView struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Compose     string   `json:"compose"`
	Deployments []string `json:"deployments"`
}

type EnvSecretView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	HasValue    bool   `json:"hasValue"`
}

type EnvFileView struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	HasContent  bool            `json:"hasContent"`
	Deployments []string        `json:"deployments"`
	Secrets     []EnvSecretView `json:"secrets"`
}

type EnvFileDetail struct {
	EnvFileView
	Content string `json:"content"`
}

type DeploymentView struct {
	ID           string                    `json:"id"`
	Name         string                    `json:"name"`
	Template     string                    `json:"template"`
	TemplateName string                    `json:"templateName"`
	EnvFiles     []string                  `json:"envFiles"`
	Targets      []modules.StackTarget     `json:"targets"`
	HostIDs      []string                  `json:"hostIds"`
	PullAlways   bool                      `json:"pullAlways"`
	Stopped      bool                      `json:"stopped"`
	RemovedHosts []string                  `json:"removedHosts,omitempty"`
	StopResults  []modules.StackHostResult `json:"stopResults,omitempty"`
}

func (o *Ops) List() (View, error) {
	cfg, err := modules.LoadStacks(o.Store)
	if err != nil {
		return View{}, apperr.New(500, "stack config: %v", err)
	}
	return View{
		Templates:   o.templateViews(cfg),
		EnvFiles:    o.envFileViews(cfg),
		Deployments: o.deploymentViews(cfg),
	}, nil
}

func (o *Ops) GetEnv(name string) (EnvFileDetail, error) {
	cfg, err := modules.LoadStacks(o.Store)
	if err != nil {
		return EnvFileDetail{}, apperr.New(500, "stack config: %v", err)
	}
	env, ok := cfg.EnvFiles[name]
	if !ok {
		return EnvFileDetail{}, apperr.New(404, "env file not found")
	}
	return EnvFileDetail{
		EnvFileView: o.envFileView(cfg, name),
		Content:     modules.StackEnvContent(o.Store, env.Name),
	}, nil
}

func (o *Ops) templateViews(cfg modules.StacksConfig) []TemplateView {
	ids := slices.SortedFunc(maps.Keys(cfg.Templates), func(a, b string) int {
		return strings.Compare(strings.ToLower(cfg.Templates[a].Name), strings.ToLower(cfg.Templates[b].Name))
	})
	out := make([]TemplateView, 0, len(ids))
	for _, id := range ids {
		out = append(out, o.templateView(cfg, id))
	}
	return out
}

func (o *Ops) templateView(cfg modules.StacksConfig, id string) TemplateView {
	used := []string{}
	for depID, dep := range cfg.Deployments {
		if dep.Template == id {
			used = append(used, depID)
		}
	}
	slices.Sort(used)
	return TemplateView{
		ID:          id,
		Name:        cfg.Templates[id].Name,
		Compose:     modules.StackCompose(o.Store, id),
		Deployments: used,
	}
}

func (o *Ops) envFileViews(cfg modules.StacksConfig) []EnvFileView {
	names := slices.SortedFunc(maps.Keys(cfg.EnvFiles), func(a, b string) int {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	out := make([]EnvFileView, 0, len(names))
	for _, name := range names {
		out = append(out, o.envFileView(cfg, name))
	}
	return out
}

func (o *Ops) envFileView(cfg modules.StacksConfig, name string) EnvFileView {
	env := cfg.EnvFiles[name]
	used := []string{}
	for depID, dep := range cfg.Deployments {
		if slices.Contains(dep.EnvFiles, name) {
			used = append(used, depID)
		}
	}
	slices.Sort(used)
	secrets := make([]EnvSecretView, 0, len(env.Secrets))
	for _, secret := range env.Secrets {
		secrets = append(secrets, EnvSecretView{
			ID:          secret.ID,
			Name:        secret.Name,
			Description: secret.Description,
			HasValue:    modules.HasEnvSecretValue(o.Store, secret.ID),
		})
	}
	return EnvFileView{
		Name:        name,
		Description: env.Description,
		HasContent:  modules.StackEnvContent(o.Store, name) != "",
		Deployments: used,
		Secrets:     secrets,
	}
}

func (o *Ops) deploymentViews(cfg modules.StacksConfig) []DeploymentView {
	ids := slices.SortedFunc(maps.Keys(cfg.Deployments), func(a, b string) int {
		return strings.Compare(strings.ToLower(cfg.Deployments[a].Name), strings.ToLower(cfg.Deployments[b].Name))
	})
	out := make([]DeploymentView, 0, len(ids))
	for _, id := range ids {
		out = append(out, o.deploymentView(cfg, id))
	}
	return out
}

func (o *Ops) deploymentView(cfg modules.StacksConfig, id string) DeploymentView {
	dep := cfg.Deployments[id]
	hostIDs := cfg.ResolveHostIDs(o.Store, dep.Targets)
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
	return DeploymentView{
		ID:           id,
		Name:         dep.Name,
		Template:     dep.Template,
		TemplateName: cfg.Templates[dep.Template].Name,
		EnvFiles:     envs,
		Targets:      targets,
		HostIDs:      hostIDs,
		PullAlways:   dep.PullAlways,
		Stopped:      dep.Stopped,
	}
}

func (o *Ops) ctx() *modules.Context {
	return &modules.Context{Store: o.Store, Vault: o.Vault}
}
