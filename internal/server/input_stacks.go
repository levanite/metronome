package server

import (
	"net/http"
	"strconv"
	"strings"

	"metronome/internal/apperr"
	"metronome/internal/modules"
	"metronome/internal/stacks"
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

type resourceInput struct {
	HostID string `json:"hostId"`
	Name   string `json:"name"`
	ID     string `json:"id"`
	Driver string `json:"driver"`
	Image  string `json:"image"`
	Action string `json:"action"`
}

func parseTemplateCreate(r *http.Request) (stacks.TemplateInput, error) {
	var in templateInput
	if err := decodeJSON(r, &in); err != nil {
		return stacks.TemplateInput{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return stacks.TemplateInput{}, apperr.New(400, "name is required")
	}
	if len(in.Compose) > modules.StackComposeMax {
		return stacks.TemplateInput{}, apperr.New(400, "compose file is too large (max %d KB)", modules.StackComposeMax/1024)
	}
	return stacks.TemplateInput{Name: name, Compose: in.Compose}, nil
}

func parseTemplateUpdate(r *http.Request) (stacks.TemplateInput, error) {
	var in templateInput
	if err := decodeJSON(r, &in); err != nil {
		return stacks.TemplateInput{}, err
	}
	if len(in.Compose) > modules.StackComposeMax {
		return stacks.TemplateInput{}, apperr.New(400, "compose file is too large (max %d KB)", modules.StackComposeMax/1024)
	}
	return stacks.TemplateInput{Name: strings.TrimSpace(in.Name), Compose: in.Compose}, nil
}

func parseEnvCreate(r *http.Request) (stacks.EnvInput, error) {
	var in envInput
	if err := decodeJSON(r, &in); err != nil {
		return stacks.EnvInput{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return stacks.EnvInput{}, apperr.New(400, "name is required")
	}
	content := ""
	if in.Content != nil {
		content = *in.Content
	}
	if len(content) > modules.StackEnvMax {
		return stacks.EnvInput{}, apperr.New(400, "env file is too large (max %d KB)", modules.StackEnvMax/1024)
	}
	secrets, err := normalizeEnvSecrets(in.Secrets, false)
	if err != nil {
		return stacks.EnvInput{}, err
	}
	return stacks.EnvInput{
		Name:        name,
		Description: strings.TrimSpace(in.Description),
		Content:     in.Content,
		Secrets:     secrets,
	}, nil
}

func parseEnvUpdate(r *http.Request) (stacks.EnvInput, error) {
	var in envInput
	if err := decodeJSON(r, &in); err != nil {
		return stacks.EnvInput{}, err
	}
	if in.Content != nil && len(*in.Content) > modules.StackEnvMax {
		return stacks.EnvInput{}, apperr.New(400, "env file is too large (max %d KB)", modules.StackEnvMax/1024)
	}
	secrets, err := normalizeEnvSecrets(in.Secrets, true)
	if err != nil {
		return stacks.EnvInput{}, err
	}
	return stacks.EnvInput{
		Name:        strings.TrimSpace(in.Name),
		Description: strings.TrimSpace(in.Description),
		Content:     in.Content,
		Secrets:     secrets,
	}, nil
}

func normalizeEnvSecrets(in []envSecretInput, update bool) ([]stacks.EnvSecretInput, error) {
	if in == nil {
		return nil, nil
	}
	seen := map[string]bool{}
	out := make([]stacks.EnvSecretInput, 0, len(in))
	for _, item := range in {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			id = modules.NewEnvSecretID()
		}
		if update {
			if seen[id] {
				return nil, apperr.New(400, "duplicate secret id")
			}
			seen[id] = true
			if !item.Clear && item.Value != nil {
				if err := validateEnvSecretValue(*item.Value); err != nil {
					return nil, err
				}
			}
		} else if item.Value != nil {
			if err := validateEnvSecretValue(*item.Value); err != nil {
				return nil, err
			}
		}
		out = append(out, stacks.EnvSecretInput{
			ID:          id,
			Name:        strings.TrimSpace(item.Name),
			Description: strings.TrimSpace(item.Description),
			Value:       item.Value,
			Clear:       item.Clear,
		})
	}
	return out, nil
}

func parseDeploymentCreate(r *http.Request) (stacks.DeploymentInput, error) {
	in, err := parseDeploymentInput(r)
	if err != nil {
		return stacks.DeploymentInput{}, err
	}
	if in.Name == "" {
		return stacks.DeploymentInput{}, apperr.New(400, "name is required")
	}
	return in, nil
}

func parseDeploymentUpdate(r *http.Request) (stacks.DeploymentInput, error) {
	return parseDeploymentInput(r)
}

func parseDeploymentInput(r *http.Request) (stacks.DeploymentInput, error) {
	var in deploymentInput
	if err := decodeJSON(r, &in); err != nil {
		return stacks.DeploymentInput{}, err
	}
	targets := make([]modules.StackTarget, 0, len(in.Targets))
	for _, t := range in.Targets {
		targets = append(targets, modules.StackTarget{
			Type: strings.TrimSpace(t.Type),
			ID:   strings.TrimSpace(t.ID),
			Name: strings.TrimSpace(t.Name),
		})
	}
	return stacks.DeploymentInput{
		Name:        strings.TrimSpace(in.Name),
		Template:    strings.TrimSpace(in.Template),
		EnvFiles:    in.EnvFiles,
		Targets:     targets,
		PullAlways:  in.PullAlways,
		StopRemoved: in.StopRemoved,
	}, nil
}

func parseContainerLogs(r *http.Request) stacks.ContainerLogsInput {
	q := r.URL.Query()
	tail := 200
	if v := strings.TrimSpace(q.Get("tail")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			tail = n
		}
	}
	if tail < 1 {
		tail = 200
	}
	if tail > 2000 {
		tail = 2000
	}
	return stacks.ContainerLogsInput{
		HostID: strings.TrimSpace(q.Get("hostId")),
		ID:     strings.TrimSpace(q.Get("id")),
		Tail:   tail,
	}
}

func parseResource(r *http.Request) (stacks.ResourceInput, error) {
	var in resourceInput
	if err := decodeJSON(r, &in); err != nil {
		return stacks.ResourceInput{}, err
	}
	return stacks.ResourceInput{
		HostID: in.HostID,
		Name:   in.Name,
		ID:     in.ID,
		Driver: in.Driver,
		Image:  in.Image,
		Action: in.Action,
	}, nil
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
