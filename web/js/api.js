function getToken() {
  return localStorage.getItem("metronome.token") || "";
}

async function api(path, { method = "GET", body } = {}) {
  const token = getToken();
  const res = await fetch(path, {
    method,
    headers: {
      "content-type": "application/json",
      ...(token ? { authorization: `Bearer ${token}` } : {}),
    },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const text = await res.text();
  if (!res.ok) throw apiError(res.status, text);
  return text ? JSON.parse(text) : null;
}

function apiError(status, text) {
  let message = `HTTP ${status}`;
  try {
    message = JSON.parse(text).error || message;
  } catch { /* not JSON */ }
  const err = new Error(message);
  err.code = status === 401 ? "unauthorized" : "api";
  err.status = status;
  return err;
}

// apiBlob downloads a binary response (e.g. the export archive) and returns the
// blob plus the server-provided filename.
async function apiBlob(path, { method = "POST", body } = {}) {
  const token = getToken();
  const res = await fetch(path, {
    method,
    headers: {
      "content-type": "application/json",
      ...(token ? { authorization: `Bearer ${token}` } : {}),
    },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (!res.ok) throw apiError(res.status, await res.text());
  const disposition = res.headers.get("content-disposition") || "";
  const match = disposition.match(/filename="([^"]+)"/);
  return { blob: await res.blob(), filename: match ? match[1] : "metronome-export.zip" };
}

// apiForm submits multipart form data (e.g. the import archive).
async function apiForm(path, formData, { method = "POST" } = {}) {
  const token = getToken();
  const res = await fetch(path, {
    method,
    headers: { ...(token ? { authorization: `Bearer ${token}` } : {}) },
    body: formData,
  });
  const text = await res.text();
  if (!res.ok) throw apiError(res.status, text);
  return text ? JSON.parse(text) : null;
}

// apiStream reads newline-delimited JSON events from a streaming endpoint.
// The caller owns cancellation through an AbortSignal.
async function apiStream(path, { signal, onEvent } = {}) {
  const token = getToken();
  const res = await fetch(path, {
    method: "GET",
    headers: token ? { authorization: `Bearer ${token}` } : {},
    signal,
  });
  if (!res.ok) throw apiError(res.status, await res.text());
  if (!res.body) throw new Error("streaming is not supported in this browser");
  const reader = res.body.getReader();
  const decoder = new TextDecoder();
  let buffer = "";
  const flushLine = (line) => {
    const text = line.trim();
    if (!text) return;
    let event;
    try {
      event = JSON.parse(text);
    } catch {
      return;
    }
    if (onEvent) onEvent(event);
  };
  try {
    for (;;) {
      const { value, done } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });
      let idx;
      while ((idx = buffer.indexOf("\n")) >= 0) {
        flushLine(buffer.slice(0, idx));
        buffer = buffer.slice(idx + 1);
      }
    }
    buffer += decoder.decode();
    if (buffer) flushLine(buffer);
  } finally {
    try {
      reader.releaseLock();
    } catch {
      // The stream is already closed or aborted.
    }
  }
}

export { getToken, api, apiBlob, apiForm, apiStream };
