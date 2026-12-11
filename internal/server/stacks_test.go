package server_test

import (
	"net/http"
	"strings"
	"testing"
)

func TestStackAndEnvLifecycle(t *testing.T) {
	ts, st := newTestServer(t, "")

	status, host := call(t, ts, "POST", "/api/hosts", map[string]any{
		"name": "edge-1", "address": "127.0.0.1", "port": 1, "username": "root",
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("create host: %d %v", status, host)
	}
	hostID, _ := host["id"].(string)

	status, stack := call(t, ts, "POST", "/api/stacks", map[string]any{
		"name":    "App",
		"compose": "services:\n  web:\n    image: nginx\n",
		"targets": []map[string]any{{"type": "host", "id": hostID}},
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("create stack: %d %v", status, stack)
	}
	stackID, _ := stack["id"].(string)
	if stackID != "app" {
		t.Fatalf("unexpected stack id %q", stackID)
	}
	if content, ok := st.Attachment("stacks/" + stackID + "/compose.yaml"); !ok || !strings.Contains(content, "nginx") {
		t.Fatalf("compose attachment = %q ok=%v", content, ok)
	}

	status, env := call(t, ts, "POST", "/api/stacks/"+stackID+"/envs", map[string]any{
		"label":   "app",
		"content": "SECRET=value\n",
		"targets": []map[string]any{{"type": "host", "id": hostID}},
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("create env: %d %v", status, env)
	}
	envName, _ := env["name"].(string)
	if envName != "app-edge-1.env" {
		t.Fatalf("generated env name = %q", envName)
	}
	if env["hasContent"] != true {
		t.Fatalf("expected env content flag: %v", env)
	}
	envPath := "stacks/" + stackID + "/" + envName
	if content, ok := st.Attachment(envPath); !ok || content != "SECRET=value\n" {
		t.Fatalf("env attachment = %q ok=%v", content, ok)
	}
	foundEnv := false
	for path, content := range st.DeclarativeFiles() {
		if strings.Contains(string(content), "SECRET=value") {
			if path != envPath {
				t.Fatalf("env content appeared in unexpected file %s", path)
			}
			foundEnv = true
		}
	}
	if !foundEnv {
		t.Fatal("env content should be in its own declarative file")
	}

	_, detail := call(t, ts, "GET", "/api/stacks/"+stackID+"/envs/"+envName, nil, "")
	if detail["content"] != "SECRET=value\n" {
		t.Fatalf("env content not returned to the editor: %v", detail)
	}
	if detail["name"] != envName || detail["hasContent"] != true {
		t.Fatalf("env detail missing metadata: %v", detail)
	}

	_, list := call(t, ts, "GET", "/api/stacks", nil, "")
	stacks, _ := list["stacks"].([]any)
	if len(stacks) != 1 {
		t.Fatalf("stacks = %v", list["stacks"])
	}
	view, _ := stacks[0].(map[string]any)
	envs, _ := view["envFiles"].([]any)
	if len(envs) != 1 {
		t.Fatalf("stack env files = %v", view["envFiles"])
	}
	if first, _ := envs[0].(map[string]any); first["name"] != envName {
		t.Fatalf("stack env name = %v", envs[0])
	}
	if hostIDs, _ := view["hostIds"].([]any); len(hostIDs) != 1 || hostIDs[0] != hostID {
		t.Fatalf("stack host ids = %v", view["hostIds"])
	}

	// Updating the stack must keep its env files.
	status, updated := call(t, ts, "PUT", "/api/stacks/"+stackID, map[string]any{
		"name":    "App",
		"compose": "services: {}",
		"targets": []map[string]any{{"type": "host", "id": hostID}},
	}, "")
	if status != http.StatusOK {
		t.Fatalf("update stack: %d %v", status, updated)
	}
	if envs, _ := updated["envFiles"].([]any); len(envs) != 1 {
		t.Fatalf("stack update dropped env files: %v", updated["envFiles"])
	}

	if status, _ := call(t, ts, "DELETE", "/api/stacks/"+stackID+"/envs/"+envName, nil, ""); status != http.StatusOK {
		t.Fatalf("delete env: %d", status)
	}
	if _, ok := st.Attachment(envPath); ok {
		t.Fatal("env attachment was not removed")
	}
	if status, _ := call(t, ts, "DELETE", "/api/stacks/"+stackID, nil, ""); status != http.StatusOK {
		t.Fatalf("delete stack: %d", status)
	}
	if _, ok := st.Attachment("stacks/" + stackID + "/compose.yaml"); ok {
		t.Fatal("compose attachment was not removed")
	}
}

func TestStackVariablesAreVaultBacked(t *testing.T) {
	ts, st := newTestServer(t, "")

	status, host := call(t, ts, "POST", "/api/hosts", map[string]any{
		"name": "edge-1", "address": "127.0.0.1", "port": 1, "username": "root",
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("create host: %d %v", status, host)
	}
	hostID, _ := host["id"].(string)
	targets := []map[string]any{{"type": "host", "id": hostID}}

	status, variable := call(t, ts, "POST", "/api/stack-vars", map[string]any{
		"name": "DB_PASSWORD", "description": "Postgres password", "value": "s3cret-value",
		"targets": targets,
	}, "")
	if status != http.StatusCreated || variable["hasValue"] != true {
		t.Fatalf("create variable: %d %v", status, variable)
	}
	varID, _ := variable["id"].(string)
	if _, found := variable["value"]; found {
		t.Fatal("variable value returned by create")
	}
	if _, ok := st.GetSecret("stack-var/" + varID); !ok {
		t.Fatal("variable value not stored in the vault")
	}
	for path, content := range st.DeclarativeFiles() {
		if strings.Contains(string(content), "s3cret-value") {
			t.Fatalf("variable value leaked into %s", path)
		}
	}

	_, list := call(t, ts, "GET", "/api/stacks", nil, "")
	vars, _ := list["variables"].([]any)
	if len(vars) != 1 {
		t.Fatalf("variables = %v", list["variables"])
	}
	v, _ := vars[0].(map[string]any)
	if v["hasValue"] != true {
		t.Fatalf("variable state = %v", vars[0])
	}
	ids, _ := v["hostIds"].([]any)
	if len(ids) != 1 || ids[0] != hostID {
		t.Fatalf("variable host ids = %v", vars[0])
	}

	status, updated := call(t, ts, "PUT", "/api/stack-vars/"+varID, map[string]any{
		"name": "DB_PASSWORD", "description": "changed", "targets": targets,
	}, "")
	if status != http.StatusOK || updated["hasValue"] != true {
		t.Fatalf("metadata-only update: %d %v", status, updated)
	}

	status, cleared := call(t, ts, "PUT", "/api/stack-vars/"+varID, map[string]any{
		"name": "DB_PASSWORD", "description": "changed", "value": "", "targets": targets,
	}, "")
	if status != http.StatusOK || cleared["hasValue"] != false {
		t.Fatalf("clear value: %d %v", status, cleared)
	}
	if _, ok := st.GetSecret("stack-var/" + varID); ok {
		t.Fatal("cleared variable still has a vault value")
	}

	if status, _ := call(t, ts, "DELETE", "/api/stack-vars/"+varID, nil, ""); status != http.StatusOK {
		t.Fatalf("delete variable: %d", status)
	}
}

func TestStackValidationRejectsUnknownHost(t *testing.T) {
	ts, _ := newTestServer(t, "")
	status, body := call(t, ts, "POST", "/api/stacks", map[string]any{
		"name":    "Bad",
		"compose": "services: {}",
		"targets": []map[string]any{{"type": "host", "id": "missing"}},
	}, "")
	if status != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d %v", status, body)
	}
}

func TestConfigEditorEditsStackFiles(t *testing.T) {
	ts, st := newTestServer(t, "")
	status, host := call(t, ts, "POST", "/api/hosts", map[string]any{
		"name": "edge-1", "address": "127.0.0.1", "port": 1, "username": "root",
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("create host: %d %v", status, host)
	}
	hostID, _ := host["id"].(string)
	status, stack := call(t, ts, "POST", "/api/stacks", map[string]any{
		"name":    "App",
		"compose": "services: {}",
		"targets": []map[string]any{{"type": "host", "id": hostID}},
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("create stack: %d %v", status, stack)
	}
	stackID, _ := stack["id"].(string)

	status, env := call(t, ts, "POST", "/api/stacks/"+stackID+"/envs", map[string]any{
		"label": "app", "content": "A=1\n",
		"targets": []map[string]any{{"type": "host", "id": hostID}},
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("create env: %d %v", status, env)
	}
	envName, _ := env["name"].(string)
	envPath := "stacks/" + stackID + "/" + envName

	if status, body := call(t, ts, "PUT", "/api/maintenance", map[string]any{"active": true}, ""); status != http.StatusOK {
		t.Fatalf("enter maintenance: %d %v", status, body)
	}
	_, filesBody := call(t, ts, "GET", "/api/config/files", nil, "")
	revision, _ := filesBody["revision"].(float64)
	rawFiles, _ := filesBody["files"].([]any)
	files := make([]map[string]string, 0, len(rawFiles))
	sawCompose, sawEnv := false, false
	for _, raw := range rawFiles {
		entry, _ := raw.(map[string]any)
		path, _ := entry["path"].(string)
		content, _ := entry["content"].(string)
		if path == "stacks/"+stackID+"/compose.yaml" {
			content = "services:\n  web:\n    image: alpine\n"
			sawCompose = true
		}
		if path == envPath {
			content = "A=2\n"
			sawEnv = true
		}
		files = append(files, map[string]string{"path": path, "content": content})
	}
	if !sawCompose {
		t.Fatal("config files did not include the stack compose file")
	}
	if !sawEnv {
		t.Fatal("config files did not include the stack env file")
	}
	status, body := call(t, ts, "PUT", "/api/config/files", map[string]any{
		"revision": int(revision),
		"files":    files,
	}, "")
	if status != http.StatusOK {
		t.Fatalf("save config files: %d %v", status, body)
	}
	content, ok := st.Attachment("stacks/" + stackID + "/compose.yaml")
	if !ok || !strings.Contains(content, "alpine") {
		t.Fatalf("compose attachment not updated: %q ok=%v", content, ok)
	}
	if content, ok := st.Attachment(envPath); !ok || content != "A=2\n" {
		t.Fatalf("env attachment not updated: %q ok=%v", content, ok)
	}
}

func TestStackRemoteSettings(t *testing.T) {
	ts, _ := newTestServer(t, "")
	status, host := call(t, ts, "POST", "/api/hosts", map[string]any{
		"name": "edge-1", "address": "127.0.0.1", "port": 1, "username": "root",
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("create host: %d %v", status, host)
	}
	hostID, _ := host["id"].(string)

	status, body := call(t, ts, "PUT", "/api/stack-settings", map[string]any{
		"remoteDir": "/srv/stacks",
		"hostDirs":  map[string]string{hostID: "/data/stacks"},
	}, "")
	if status != http.StatusOK {
		t.Fatalf("save settings: %d %v", status, body)
	}
	if body["remoteDir"] != "/srv/stacks" {
		t.Fatalf("remoteDir = %v", body["remoteDir"])
	}

	_, list := call(t, ts, "GET", "/api/stacks", nil, "")
	if list["remoteDir"] != "/srv/stacks" {
		t.Fatalf("listed remoteDir = %v", list["remoteDir"])
	}
	dirs, _ := list["hostDirs"].(map[string]any)
	if dirs[hostID] != "/data/stacks" {
		t.Fatalf("listed hostDirs = %v", list["hostDirs"])
	}

	status, bad := call(t, ts, "PUT", "/api/stack-settings", map[string]any{
		"remoteDir": "relative/path",
	}, "")
	if status != http.StatusBadRequest {
		t.Fatalf("relative dir should be rejected: %d %v", status, bad)
	}
}

func TestStackEnvFileNameFromTargets(t *testing.T) {
	ts, _ := newTestServer(t, "")
	status, stack := call(t, ts, "POST", "/api/stacks", map[string]any{"name": "App"}, "")
	if status != http.StatusCreated {
		t.Fatalf("create stack: %d %v", status, stack)
	}
	stackID, _ := stack["id"].(string)
	status, env := call(t, ts, "POST", "/api/stacks/"+stackID+"/envs", map[string]any{
		"label":   "app",
		"targets": []map[string]any{{"type": "group", "name": "media"}},
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("create env: %d %v", status, env)
	}
	if env["name"] != "app-media.env" {
		t.Fatalf("env name = %v, want app-media.env", env["name"])
	}
}

func TestStackEnvRenameMovesAttachment(t *testing.T) {
	ts, st := newTestServer(t, "")
	createHost := func(name string) string {
		status, host := call(t, ts, "POST", "/api/hosts", map[string]any{
			"name": name, "address": "127.0.0.1", "port": 1, "username": "root",
		}, "")
		if status != http.StatusCreated {
			t.Fatalf("create host %s: %d %v", name, status, host)
		}
		id, _ := host["id"].(string)
		return id
	}
	h1, h2 := createHost("edge-1"), createHost("edge-2")

	status, stack := call(t, ts, "POST", "/api/stacks", map[string]any{
		"name": "App",
		"targets": []map[string]any{
			{"type": "host", "id": h1},
			{"type": "host", "id": h2},
		},
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("create stack: %d %v", status, stack)
	}
	stackID, _ := stack["id"].(string)

	status, env := call(t, ts, "POST", "/api/stacks/"+stackID+"/envs", map[string]any{
		"label": "app", "content": "A=1\n",
		"targets": []map[string]any{{"type": "host", "id": h1}},
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("create env: %d %v", status, env)
	}
	if _, ok := st.Attachment("stacks/" + stackID + "/app-edge-1.env"); !ok {
		t.Fatal("initial env attachment missing")
	}

	status, updated := call(t, ts, "PUT", "/api/stacks/"+stackID+"/envs/app-edge-1.env", map[string]any{
		"label": "app", "targets": []map[string]any{{"type": "host", "id": h2}},
	}, "")
	if status != http.StatusOK {
		t.Fatalf("update env: %d %v", status, updated)
	}
	if updated["name"] != "app-edge-2.env" {
		t.Fatalf("updated name = %v", updated["name"])
	}
	if _, ok := st.Attachment("stacks/" + stackID + "/app-edge-1.env"); ok {
		t.Fatal("old env attachment was not removed")
	}
	if content, ok := st.Attachment("stacks/" + stackID + "/app-edge-2.env"); !ok || content != "A=1\n" {
		t.Fatalf("moved env attachment = %q ok=%v", content, ok)
	}
}

func TestStackEnvTargetMustBeAssignedToStack(t *testing.T) {
	ts, _ := newTestServer(t, "")
	createHost := func(name string) string {
		status, host := call(t, ts, "POST", "/api/hosts", map[string]any{
			"name": name, "address": "127.0.0.1", "port": 1, "username": "root",
		}, "")
		if status != http.StatusCreated {
			t.Fatalf("create host %s: %d %v", name, status, host)
		}
		id, _ := host["id"].(string)
		return id
	}
	assigned, other := createHost("edge-1"), createHost("edge-2")

	status, stack := call(t, ts, "POST", "/api/stacks", map[string]any{
		"name": "App", "targets": []map[string]any{{"type": "host", "id": assigned}},
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("create stack: %d %v", status, stack)
	}
	stackID, _ := stack["id"].(string)

	status, body := call(t, ts, "POST", "/api/stacks/"+stackID+"/envs", map[string]any{
		"label": "app", "content": "A=1\n",
		"targets": []map[string]any{{"type": "host", "id": other}},
	}, "")
	if status != http.StatusBadRequest {
		t.Fatalf("env target outside stack: status %d %v", status, body)
	}
}
