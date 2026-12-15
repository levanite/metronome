package server_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func createTestHost(t *testing.T, ts *httptest.Server, name string) string {
	t.Helper()
	status, host := call(t, ts, "POST", "/api/hosts", map[string]any{
		"name": name, "address": "127.0.0.1", "port": 1, "username": "root",
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("create host %s: %d %v", name, status, host)
	}
	id, _ := host["id"].(string)
	return id
}

func TestTemplateEnvDeploymentLifecycle(t *testing.T) {
	ts, st := newTestServer(t, "")
	hostID := createTestHost(t, ts, "edge-1")

	status, template := call(t, ts, "POST", "/api/stacks/templates", map[string]any{
		"name":    "App",
		"compose": "services:\n  web:\n    image: nginx\n",
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("create template: %d %v", status, template)
	}
	templateID, _ := template["id"].(string)
	if templateID != "app" {
		t.Fatalf("template id = %q", templateID)
	}
	if content, ok := st.Attachment("stacks/app/compose.yaml"); !ok || !strings.Contains(content, "nginx") {
		t.Fatalf("compose attachment = %q ok=%v", content, ok)
	}

	status, env := call(t, ts, "POST", "/api/stacks/envs", map[string]any{
		"name":        "app.env",
		"description": "Shared app values",
		"content":     "SECRET=value\n",
		"secrets": []map[string]any{{
			"name": "DB_PASSWORD", "description": "Postgres password", "value": "s3cret",
		}},
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("create env: %d %v", status, env)
	}
	if env["hasContent"] != true {
		t.Fatalf("env content flag: %v", env)
	}
	if content, ok := st.Attachment("stacks/env/app.env"); !ok || content != "SECRET=value\n" {
		t.Fatalf("env attachment = %q ok=%v", content, ok)
	}
	secrets, _ := env["secrets"].([]any)
	if len(secrets) != 1 {
		t.Fatalf("env secrets = %v", env["secrets"])
	}
	secret, _ := secrets[0].(map[string]any)
	secretID, _ := secret["id"].(string)
	if secretID == "" || secret["hasValue"] != true {
		t.Fatalf("secret metadata = %v", secret)
	}
	if _, found := secret["value"]; found {
		t.Fatal("secret value returned by create")
	}
	if _, ok := st.GetSecret("stack-env-secret/" + secretID); !ok {
		t.Fatal("secret value not stored in the vault")
	}

	status, deployment := call(t, ts, "POST", "/api/stacks/deployments", map[string]any{
		"name":     "App",
		"template": templateID,
		"envFiles": []string{"app.env"},
		"targets":  []map[string]any{{"type": "host", "id": hostID}},
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("create deployment: %d %v", status, deployment)
	}
	deploymentID, _ := deployment["id"].(string)
	if deploymentID != "app" {
		t.Fatalf("deployment id = %q", deploymentID)
	}
	if hosts, _ := deployment["hostIds"].([]any); len(hosts) != 1 || hosts[0] != hostID {
		t.Fatalf("deployment host ids = %v", deployment["hostIds"])
	}
	if envs, _ := deployment["envFiles"].([]any); len(envs) != 1 || envs[0] != "app.env" {
		t.Fatalf("deployment env files = %v", deployment["envFiles"])
	}

	_, detail := call(t, ts, "GET", "/api/stacks/envs/app.env", nil, "")
	if detail["content"] != "SECRET=value\n" {
		t.Fatalf("env content not returned to the editor: %v", detail)
	}
	if secrets, _ := detail["secrets"].([]any); len(secrets) != 1 {
		t.Fatalf("env detail secrets = %v", detail["secrets"])
	}

	// A metadata-only save keeps the stored secret value.
	status, updated := call(t, ts, "PUT", "/api/stacks/envs/app.env", map[string]any{
		"name": "app.env", "description": "changed", "secrets": []map[string]any{{"id": secretID, "name": "DB_PASSWORD"}},
	}, "")
	if status != http.StatusOK {
		t.Fatalf("update env: %d %v", status, updated)
	}
	if _, ok := st.GetSecret("stack-env-secret/" + secretID); !ok {
		t.Fatal("metadata-only save dropped the secret value")
	}

	_, list := call(t, ts, "GET", "/api/stacks", nil, "")
	templates, _ := list["templates"].([]any)
	if len(templates) != 1 {
		t.Fatalf("templates = %v", list["templates"])
	}
	usedBy, _ := templates[0].(map[string]any)["deployments"].([]any)
	if len(usedBy) != 1 || usedBy[0] != deploymentID {
		t.Fatalf("template usage = %v", templates[0])
	}
	envFiles, _ := list["envFiles"].([]any)
	if len(envFiles) != 1 {
		t.Fatalf("env files = %v", list["envFiles"])
	}

	// Updating the deployment must keep its env files.
	status, updated = call(t, ts, "PUT", "/api/stacks/deployments/"+deploymentID, map[string]any{
		"name":     "App",
		"template": templateID,
		"envFiles": []string{"app.env"},
		"targets":  []map[string]any{{"type": "host", "id": hostID}},
	}, "")
	if status != http.StatusOK {
		t.Fatalf("update deployment: %d %v", status, updated)
	}
	if envs, _ := updated["envFiles"].([]any); len(envs) != 1 {
		t.Fatalf("deployment update dropped env files: %v", updated["envFiles"])
	}

	// A template that is in use cannot be deleted.
	if status, body := call(t, ts, "DELETE", "/api/stacks/templates/"+templateID, nil, ""); status != http.StatusConflict {
		t.Fatalf("delete in-use template: %d %v", status, body)
	}

	// Deleting the env file removes it from the deployment and drops content.
	if status, _ := call(t, ts, "DELETE", "/api/stacks/envs/app.env", nil, ""); status != http.StatusOK {
		t.Fatalf("delete env: %d", status)
	}
	if _, ok := st.Attachment("stacks/env/app.env"); ok {
		t.Fatal("env attachment was not removed")
	}
	if _, ok := st.GetSecret("stack-env-secret/" + secretID); ok {
		t.Fatal("env delete left its secret value in the vault")
	}
	_, list = call(t, ts, "GET", "/api/stacks", nil, "")
	envs, _ := list["deployments"].([]any)
	if len(envs) != 1 {
		t.Fatalf("deployments = %v", list["deployments"])
	}
	if refs, _ := envs[0].(map[string]any)["envFiles"].([]any); len(refs) != 0 {
		t.Fatalf("deployment kept a deleted env file: %v", refs)
	}

	// Deleting the deployment leaves the template attached and reusable.
	if status, _ := call(t, ts, "DELETE", "/api/stacks/deployments/"+deploymentID, nil, ""); status != http.StatusOK {
		t.Fatalf("delete deployment: %d", status)
	}
	if _, ok := st.Attachment("stacks/app/compose.yaml"); !ok {
		t.Fatal("template attachment was removed with the deployment")
	}
	if status, _ := call(t, ts, "DELETE", "/api/stacks/templates/"+templateID, nil, ""); status != http.StatusOK {
		t.Fatalf("delete template: %d", status)
	}
	if _, ok := st.Attachment("stacks/app/compose.yaml"); ok {
		t.Fatal("compose attachment was not removed")
	}
}

func TestDeploymentValidationRejectsUnknownHost(t *testing.T) {
	ts, _ := newTestServer(t, "")
	status, template := call(t, ts, "POST", "/api/stacks/templates", map[string]any{"name": "Bad", "compose": "services: {}"}, "")
	if status != http.StatusCreated {
		t.Fatalf("create template: %d %v", status, template)
	}
	templateID, _ := template["id"].(string)
	status, body := call(t, ts, "POST", "/api/stacks/deployments", map[string]any{
		"name":     "Bad",
		"template": templateID,
		"targets":  []map[string]any{{"type": "host", "id": "missing"}},
	}, "")
	if status != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d %v", status, body)
	}
}

func TestDeploymentPullAlwaysAndTargetRemoval(t *testing.T) {
	ts, _ := newTestServer(t, "")
	hostA := createTestHost(t, ts, "edge-a")
	hostB := createTestHost(t, ts, "edge-b")

	status, template := call(t, ts, "POST", "/api/stacks/templates", map[string]any{
		"name": "App", "compose": "services:\n  web:\n    image: nginx\n",
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("create template: %d %v", status, template)
	}
	templateID, _ := template["id"].(string)

	status, deployment := call(t, ts, "POST", "/api/stacks/deployments", map[string]any{
		"name": "App", "template": templateID, "pullAlways": true,
		"targets": []map[string]any{{"type": "host", "id": hostA}, {"type": "host", "id": hostB}},
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("create deployment: %d %v", status, deployment)
	}
	deploymentID, _ := deployment["id"].(string)
	if deployment["pullAlways"] != true {
		t.Fatalf("pullAlways not saved: %v", deployment)
	}

	// Removing hostB confirms in the UI and asks the server to stop it there.
	status, updated := call(t, ts, "PUT", "/api/stacks/deployments/"+deploymentID, map[string]any{
		"name": "App", "template": templateID, "pullAlways": true, "stopRemoved": true,
		"targets": []map[string]any{{"type": "host", "id": hostA}},
	}, "")
	if status != http.StatusOK {
		t.Fatalf("update deployment: %d %v", status, updated)
	}
	if hosts, _ := updated["hostIds"].([]any); len(hosts) != 1 || hosts[0] != hostA {
		t.Fatalf("hostIds after removal = %v", updated["hostIds"])
	}
	removed, _ := updated["removedHosts"].([]any)
	if len(removed) != 1 || removed[0] != hostB {
		t.Fatalf("removedHosts = %v", updated["removedHosts"])
	}
	results, _ := updated["stopResults"].([]any)
	if len(results) != 1 {
		t.Fatalf("stopResults = %v", updated["stopResults"])
	}
	result, _ := results[0].(map[string]any)
	if result["hostId"] != hostB || result["ok"] == true {
		t.Fatalf("stop result = %v", result)
	}

	// The saved view keeps the toggle and the reduced target set.
	_, list := call(t, ts, "GET", "/api/stacks", nil, "")
	deps, _ := list["deployments"].([]any)
	view, _ := deps[0].(map[string]any)
	if view["pullAlways"] != true {
		t.Fatalf("listed pullAlways = %v", view["pullAlways"])
	}
}

func TestDeploymentCreateRequiresRunnableConfig(t *testing.T) {
	ts, _ := newTestServer(t, "")
	hostID := createTestHost(t, ts, "edge-1")

	// A template without a Compose file cannot be deployed.
	status, template := call(t, ts, "POST", "/api/stacks/templates", map[string]any{"name": "Empty"}, "")
	if status != http.StatusCreated {
		t.Fatalf("create template: %d %v", status, template)
	}
	templateID, _ := template["id"].(string)
	status, body := call(t, ts, "POST", "/api/stacks/deployments", map[string]any{
		"name": "Empty", "template": templateID,
		"targets": []map[string]any{{"type": "host", "id": hostID}},
	}, "")
	if status != http.StatusBadRequest {
		t.Fatalf("empty compose: expected 400, got %d %v", status, body)
	}

	// A deployment with no targets cannot be deployed either.
	status, template = call(t, ts, "POST", "/api/stacks/templates", map[string]any{"name": "App", "compose": "services: {}"}, "")
	if status != http.StatusCreated {
		t.Fatalf("create template: %d %v", status, template)
	}
	templateID, _ = template["id"].(string)
	status, body = call(t, ts, "POST", "/api/stacks/deployments", map[string]any{
		"name": "No targets", "template": templateID,
	}, "")
	if status != http.StatusBadRequest {
		t.Fatalf("no targets: expected 400, got %d %v", status, body)
	}

	// An empty group resolves to no hosts.
	status, body = call(t, ts, "POST", "/api/stacks/deployments", map[string]any{
		"name": "Empty group", "template": templateID,
		"targets": []map[string]any{{"type": "group", "name": "empty-group"}},
	}, "")
	if status != http.StatusBadRequest {
		t.Fatalf("empty group: expected 400, got %d %v", status, body)
	}
}

func TestDeploymentRejectsUnknownTemplateAndEnv(t *testing.T) {
	ts, _ := newTestServer(t, "")
	status, body := call(t, ts, "POST", "/api/stacks/deployments", map[string]any{
		"name": "Missing", "template": "nope",
	}, "")
	if status != http.StatusBadRequest {
		t.Fatalf("unknown template: %d %v", status, body)
	}
	status, template := call(t, ts, "POST", "/api/stacks/templates", map[string]any{"name": "App", "compose": "services: {}"}, "")
	if status != http.StatusCreated {
		t.Fatalf("create template: %d %v", status, template)
	}
	templateID, _ := template["id"].(string)
	status, body = call(t, ts, "POST", "/api/stacks/deployments", map[string]any{
		"name": "Missing", "template": templateID, "envFiles": []string{"missing.env"},
	}, "")
	if status != http.StatusBadRequest {
		t.Fatalf("unknown env file: %d %v", status, body)
	}
}

func TestEnvRenameMovesAttachmentAndReferences(t *testing.T) {
	ts, st := newTestServer(t, "")
	hostID := createTestHost(t, ts, "edge-1")
	status, env := call(t, ts, "POST", "/api/stacks/envs", map[string]any{"name": "old.env", "content": "A=1\n"}, "")
	if status != http.StatusCreated {
		t.Fatalf("create env: %d %v", status, env)
	}
	status, template := call(t, ts, "POST", "/api/stacks/templates", map[string]any{"name": "App", "compose": "services: {}"}, "")
	if status != http.StatusCreated {
		t.Fatalf("create template: %d %v", status, template)
	}
	templateID, _ := template["id"].(string)
	status, deployment := call(t, ts, "POST", "/api/stacks/deployments", map[string]any{
		"name": "App", "template": templateID, "envFiles": []string{"old.env"},
		"targets": []map[string]any{{"type": "host", "id": hostID}},
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("create deployment: %d %v", status, deployment)
	}
	deploymentID, _ := deployment["id"].(string)

	status, updated := call(t, ts, "PUT", "/api/stacks/envs/old.env", map[string]any{"name": "new.env"}, "")
	if status != http.StatusOK {
		t.Fatalf("rename env: %d %v", status, updated)
	}
	if _, ok := st.Attachment("stacks/env/old.env"); ok {
		t.Fatal("old env attachment was not removed")
	}
	if content, ok := st.Attachment("stacks/env/new.env"); !ok || content != "A=1\n" {
		t.Fatalf("moved env attachment = %q ok=%v", content, ok)
	}
	// A metadata-only update must not delete the content.
	if status, body := call(t, ts, "PUT", "/api/stacks/envs/new.env", map[string]any{"name": "new.env", "description": "changed"}, ""); status != http.StatusOK {
		t.Fatalf("metadata update: %d %v", status, body)
	}
	if content, ok := st.Attachment("stacks/env/new.env"); !ok || content != "A=1\n" {
		t.Fatalf("metadata update changed content: %q ok=%v", content, ok)
	}
	_, list := call(t, ts, "GET", "/api/stacks", nil, "")
	deps, _ := list["deployments"].([]any)
	if len(deps) != 1 {
		t.Fatalf("deployments = %v", list["deployments"])
	}
	view, _ := deps[0].(map[string]any)
	refs, _ := view["envFiles"].([]any)
	if len(refs) != 1 || refs[0] != "new.env" {
		t.Fatalf("deployment env refs = %v", view["envFiles"])
	}
	_ = deploymentID
}

func TestConfigEditorHidesContainerFiles(t *testing.T) {
	ts, st := newTestServer(t, "")
	status, template := call(t, ts, "POST", "/api/stacks/templates", map[string]any{
		"name": "App", "compose": "services: {}",
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("create template: %d %v", status, template)
	}
	templateID, _ := template["id"].(string)
	status, env := call(t, ts, "POST", "/api/stacks/envs", map[string]any{"name": "app.env", "content": "A=1\n"}, "")
	if status != http.StatusCreated {
		t.Fatalf("create env: %d %v", status, env)
	}

	if status, body := call(t, ts, "PUT", "/api/maintenance", map[string]any{"active": true}, ""); status != http.StatusOK {
		t.Fatalf("enter maintenance: %d %v", status, body)
	}
	_, filesBody := call(t, ts, "GET", "/api/config/files", nil, "")
	revision, _ := filesBody["revision"].(float64)
	rawFiles, _ := filesBody["files"].([]any)
	files := make([]map[string]string, 0, len(rawFiles))
	for _, raw := range rawFiles {
		entry, _ := raw.(map[string]any)
		path, _ := entry["path"].(string)
		content, _ := entry["content"].(string)
		if path == "stacks/"+templateID+"/compose.yaml" || path == "stacks/env/app.env" {
			t.Fatalf("config editor should hide container file %q", path)
		}
		files = append(files, map[string]string{"path": path, "content": content})
	}

	// Saving the visible files must not drop attachments the module owns.
	status, body := call(t, ts, "PUT", "/api/config/files", map[string]any{
		"revision": int(revision),
		"files":    files,
	}, "")
	if status != http.StatusOK {
		t.Fatalf("save config files: %d %v", status, body)
	}
	if content, ok := st.Attachment("stacks/" + templateID + "/compose.yaml"); !ok || !strings.Contains(content, "services: {}") {
		t.Fatalf("compose attachment was dropped: %q ok=%v", content, ok)
	}
	if content, ok := st.Attachment("stacks/env/app.env"); !ok || content != "A=1\n" {
		t.Fatalf("env attachment was dropped: %q ok=%v", content, ok)
	}
}

func TestDeploymentDeleteRemovesDefinition(t *testing.T) {
	ts, st := newTestServer(t, "")
	hostID := createTestHost(t, ts, "edge-1")

	status, template := call(t, ts, "POST", "/api/stacks/templates", map[string]any{"name": "App", "compose": "services: {}"}, "")
	if status != http.StatusCreated {
		t.Fatalf("create template: %d %v", status, template)
	}
	templateID, _ := template["id"].(string)
	status, deployment := call(t, ts, "POST", "/api/stacks/deployments", map[string]any{
		"name": "App", "template": templateID,
		"targets": []map[string]any{{"type": "host", "id": hostID}},
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("create deployment: %d %v", status, deployment)
	}
	deploymentID, _ := deployment["id"].(string)

	// Delete removes the definition without waiting for unreachable hosts;
	// remote cleanup runs in the background.
	status, body := call(t, ts, "DELETE", "/api/stacks/deployments/"+deploymentID, nil, "")
	if status != http.StatusOK {
		t.Fatalf("delete with unreachable host: %d %v", status, body)
	}
	if _, ok := st.Attachment("stacks/" + templateID + "/compose.yaml"); !ok {
		t.Fatal("template attachment should outlive the deployment")
	}
	_, list := call(t, ts, "GET", "/api/stacks", nil, "")
	if deps, _ := list["deployments"].([]any); len(deps) != 0 {
		t.Fatalf("deployment still present: %v", list["deployments"])
	}
}

func TestContainerLogStreamEncodesEvents(t *testing.T) {
	ts, _ := newTestServer(t, "")
	res, err := http.Get(ts.URL + "/api/stacks/resources/containers/logs?follow=1")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("stream status = %d", res.StatusCode)
	}
	if ct := res.Header.Get("content-type"); !strings.HasPrefix(ct, "application/x-ndjson") {
		t.Fatalf("content-type = %q", ct)
	}
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"streaming":true`) {
		t.Fatalf("stream lines = %q", lines)
	}
	if !strings.Contains(lines[1], `"error":"container id is required"`) {
		t.Fatalf("stream error line = %q", lines[1])
	}
}

func TestContainerLogsValidatesInputBeforeHostLookup(t *testing.T) {
	ts, _ := newTestServer(t, "")
	status, body := call(t, ts, http.MethodGet, "/api/stacks/resources/containers/logs", nil, "")
	if status != http.StatusBadRequest {
		t.Fatalf("logs status = %d, body = %v", status, body)
	}
	if body["error"] != "container id is required" {
		t.Fatalf("logs error = %v", body["error"])
	}
	status, body = call(t, ts, http.MethodGet, "/api/stacks/resources/containers/logs?hostId=h1&id=bad%20id", nil, "")
	if status != http.StatusBadRequest || body["error"] != "invalid container id" {
		t.Fatalf("invalid id status = %d, body = %v", status, body)
	}
}
