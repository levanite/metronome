import { esc } from "./util.js";

// Progress shown next to the item being acted on. Server operations and direct
// requests feed separate maps so one cannot clear the other's marker.
const local = new Map();
const operations = new Map();
const idleDisabled = new WeakMap();

function activityKey(...parts) {
  return parts.map((part) => encodeURIComponent(String(part ?? ""))).join("/");
}

function normalize(activity) {
  const source = activity && typeof activity === "object" ? activity : {};
  return {
    message: typeof source.message === "string" ? source.message : "",
    done: Number(source.done) || 0,
    total: Number(source.total) || 0,
  };
}

function activityFor(key) {
  const localActivity = local.get(key);
  const operationActivity = operations.get(key);
  if (localActivity && operationActivity) {
    return {
      message: operationActivity.message || localActivity.message,
      done: operationActivity.total > 0 ? operationActivity.done : localActivity.done,
      total: operationActivity.total > 0 ? operationActivity.total : localActivity.total,
    };
  }
  return operationActivity || localActivity || null;
}

function hasActivity(key) {
  return Boolean(activityFor(key));
}

function hasAnyActivity() {
  return local.size > 0 || operations.size > 0;
}

function activityContent(activity) {
  if (!activity) return "";
  const text = activity.message ? `<span class="item-activity-text">${esc(activity.message)}</span>` : "";
  const count = activity.total > 0
    ? `<span class="item-activity-count">${Math.min(activity.done, activity.total)}/${activity.total}</span>`
    : "";
  return `${text}${count}`;
}

// The slot stays in the DOM while idle so progress updates repaint only its
// contents instead of rebuilding the page. The loading class draws the spinner.
function itemActivityHTML(key) {
  const activity = activityFor(key);
  const title = activity && activity.message ? ` title="${esc(activity.message)}"` : "";
  return `<span class="item-activity${activity ? " loading" : ""}" data-item-activity="${esc(key)}"${title}>${activityContent(activity)}</span>`;
}

function syncItemControls(node, busy) {
  node.querySelectorAll("button.btn, button.row-action").forEach((control) => {
    if (busy) {
      if (!idleDisabled.has(control)) idleDisabled.set(control, control.disabled);
      control.disabled = true;
      return;
    }
    if (idleDisabled.has(control)) {
      control.disabled = idleDisabled.get(control);
      idleDisabled.delete(control);
    }
  });
}

function paintItemActivities(root = document) {
  root.querySelectorAll("[data-item-activity]").forEach((node) => {
    const activity = activityFor(node.getAttribute("data-item-activity"));
    node.classList.toggle("loading", Boolean(activity));
    node.innerHTML = activityContent(activity);
    if (activity && activity.message) node.title = activity.message;
    else node.removeAttribute("title");
  });
  root.querySelectorAll("[data-item-key]").forEach((node) => {
    const busy = hasActivity(node.getAttribute("data-item-key"));
    node.classList.toggle("item-busy", busy);
    syncItemControls(node, busy);
  });
}

function setLocalActivities(entries) {
  for (const [key, activity] of entries) local.set(key, normalize(activity));
  paintItemActivities();
}

function clearLocalActivities(keys) {
  let changed = false;
  for (const key of keys) changed = local.delete(key) || changed;
  if (changed) paintItemActivities();
}

function setLocalActivity(key, activity) {
  setLocalActivities([[key, activity]]);
}

function clearLocalActivity(key) {
  clearLocalActivities([key]);
}

function setOperationActivities(entries) {
  operations.clear();
  for (const [key, activity] of entries) operations.set(key, normalize(activity));
  paintItemActivities();
}

export {
  activityKey,
  activityFor,
  hasActivity,
  hasAnyActivity,
  itemActivityHTML,
  paintItemActivities,
  setLocalActivity,
  clearLocalActivity,
  setLocalActivities,
  clearLocalActivities,
  setOperationActivities,
};
