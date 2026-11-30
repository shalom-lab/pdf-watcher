"use strict";

const el = id => document.getElementById(id);
const token = location.hash.slice(1);
const tabs = [...document.querySelectorAll('[role="tab"]')];
let saved;
let profiles = [];
let selected;
let defaultID;
let english = !navigator.language.startsWith("zh");
let probeSerial = 0;
const t = (zh, en) => english ? en : zh;

function translate(root = document) {
  for (const node of root.querySelectorAll("[data-en]")) {
    node.dataset.zh ??= node.textContent;
    node.textContent = t(node.dataset.zh, node.dataset.en);
  }
  document.documentElement.lang = english ? "en" : "zh-CN";
  document.title = "pdf-watcher · " + t("设置", "Settings");
}

function activate(tab) {
  const viewingGuide = tab.id === "tab-guide";
  if (viewingGuide) {
    const previous = tabs.find(item => item.getAttribute("aria-selected") === "true");
    if (previous && previous !== tab) el("guide-" + previous.id.slice(4)).open = true;
  }
  el("saveSettings").hidden = viewingGuide;
  for (const item of tabs) {
    const active = item === tab;
    item.setAttribute("aria-selected", String(active));
    item.tabIndex = active ? 0 : -1;
    el(item.getAttribute("aria-controls")).hidden = !active;
  }
}
for (const [i, tab] of tabs.entries()) {
  tab.onclick = () => activate(tab);
  tab.onkeydown = event => {
    const indices = {ArrowRight: i + 1, ArrowLeft: i - 1, Home: 0, End: tabs.length - 1};
    if (!(event.key in indices)) return;
    event.preventDefault();
    const next = tabs[(indices[event.key] + tabs.length) % tabs.length];
    activate(next);
    next.focus();
  };
}

function errorText(code, status) {
  const messages = {
    openYaml: t("记事本未能打开 settings.yaml。", "Notepad could not open settings.yaml."),
    key: t("请填写该服务商的 API 密钥。", "Enter the provider API key."),
    model: t("请先选择模型。", "Select a model first."),
    endpoint: t("请选择 OpenAI 或 DeepSeek 后重试。", "Select OpenAI or DeepSeek and try again."),
    timeout: t("连接超时，请检查网络或调大超时值。", "Timed out. Check the network or increase the timeout."),
    network: t("无法连接服务商，请检查网络和代理设置。", "Cannot reach the provider. Check network and proxy settings."),
    response: t("接口响应格式不符。", "Unexpected API response."),
    400: t("请检查所填配置及目录路径。", "Check the settings and folder paths."),
    401: t("密钥无效，请检查后重试。", "Invalid API key."),
    402: t("账户余额不足。", "Insufficient account balance."),
    403: t("请求被拒绝，请检查访问权限。", "Access denied. Check permissions."),
    404: t("接口或模型不可用。", "Endpoint or model unavailable."),
    409: t("配置已被修改，请刷新页面后再保存。", "Settings changed. Reload the page before saving."),
    429: t("请求受限，请检查配额或稍后再试。", "Rate limit or quota reached. Try again later.")
  };
  if (code === "provider" && status === 400) return t("服务商拒绝了请求（HTTP 400），请检查端点和所选模型。", "The provider rejected the request (HTTP 400). Check the endpoint and model.");
  return messages[code] || messages[status] || t("请求失败", "Request failed") + " (HTTP " + status + ")";
}

async function api(path, body) {
  const response = await fetch(path, {
    method: body ? "POST" : "GET",
    headers: {Authorization: "Bearer " + token, "Content-Type": "application/json"},
    body: body ? JSON.stringify(body) : undefined
  });
  if (!response.ok) {
    const info = await response.json().catch(() => ({}));
    throw new Error(errorText(info.error, info.upstream || response.status));
  }
  return response;
}

function models(ids, selection) {
  const select = el("model");
  select.replaceChildren();
  select.add(new Option(t("选择模型", "Select model"), ""));
  for (const id of new Set(ids.filter(Boolean))) select.add(new Option(id, id));
  select.value = selection || "";
}

function originalProfile() {
  return saved.Profiles.find(p => p.ID === selected.ID);
}

function captureProfile() {
  if (!selected) return;
  Object.assign(selected, {
    Provider: el("provider").value, Model: el("model").value,
    Disabled: !el("profileEnabled").checked, TimeoutSec: Number(el("timeout").value),
    Key: el("key").value.trim(), ClearKey: el("clearKey").checked,
    modelList: [...el("model").options].map(option => option.value)
  });
}

function profileList() {
  const select = el("profileSelect");
  select.replaceChildren();
  for (const [index, p] of profiles.entries()) {
    const name = {openai: "OpenAI", deepseek: "DeepSeek"}[p.Provider];
    const labels = [name, p.Model];
    if (p.ID === defaultID) labels.push(t("默认", "Default"));
    if (p.Disabled) labels.push(t("停用", "Disabled"));
    select.add(new Option((index + 1) + ". " + labels.filter(Boolean).join(" · "), p.ID));
  }
  if (!selected) select.add(new Option(t("暂无配置", "No configurations"), ""));
  select.disabled = !selected;
  select.value = selected?.ID || "";
  el("defaultProfile").disabled = !selected || selected.ID === defaultID;
  el("removeProfile").disabled = !selected;
}

function editProfile(profile) {
  selected = profile;
  profileList();
  el("profileEditor").disabled = el("profileEditor").hidden = !profile;
  invalidateProbe();
  if (!profile) {
    el("key").value = "";
    return;
  }
  el("provider").value = profile.Provider;
  el("profileEnabled").checked = !profile.Disabled;
  models(profile.modelList || [profile.Model], profile.Model);
  el("timeout").value = profile.TimeoutSec;
  el("key").value = profile.Key || "";
  el("clearKey").checked = !!profile.ClearKey;
  hints();
}

function hints() {
  const provider = el("provider").value;
  const original = originalProfile();
  const existing = original?.HasKey && provider === original.Provider;
  el("clearKey").disabled = !existing;
  el("keyState").textContent = existing
    ? t("已配置。留空保留现有密钥。", "Saved. Leave blank to keep the key.")
    : original?.HasKey ? t("更换此配置的服务商后需填入新密钥。", "Enter a new key when changing this configuration’s provider.")
      : t("填入密钥后可获取模型。", "Enter a key to fetch models.");

}

function invalidateProbe() {
  probeSerial++;
  el("getModels").disabled = el("test").disabled = false;
  el("probeStatus").textContent = t("测试会向所选模型发送一条简短文本。", "The test sends a short text request to the selected model.");
}

async function probe(list) {
  const mine = ++probeSerial;
  el("getModels").disabled = el("test").disabled = true;
  const status = el("probeStatus");
  status.textContent = list ? t("正在获取模型…", "Fetching models…") : t("正在测试模型…", "Testing model…");
  try {
    const draft = {ID: selected.ID, Provider: el("provider").value, Key: el("key").value.trim(), ClearKey: el("clearKey").checked,
      Model: el("model").value, TimeoutSec: Number(el("timeout").value)};
    const data = await (await api(list ? "/models" : "/test", draft)).json();
    if (mine !== probeSerial) return;
    if (!list) {
      status.textContent = t("Responses 连接成功 · ", "Responses connected · ") + draft.Model;
      return;
    }
    const ids = data.models;
    const original = originalProfile();
    const stored = draft.Provider === original?.Provider ? original.Model : "";
    const selection = ids.includes(draft.Model) || draft.Model === stored ? draft.Model : "";
    models([stored, ...ids], selection);
    captureProfile();
    profileList();
    status.textContent = t("账户返回 " + ids.length + " 个模型。", ids.length + " models returned.");
    if (stored && !ids.includes(stored)) status.textContent += t(" 当前配置的模型未出现在列表中。", " The saved model is absent from the list.");
  } catch (error) {
    if (mine === probeSerial) status.textContent = error.message;
  } finally {
    if (mine === probeSerial) el("getModels").disabled = el("test").disabled = false;
  }
}

function addFolder(dir = {Path:"", Enable:true}) {
  const row = el("folderTemplate").content.firstElementChild.cloneNode(true);
  translate(row);
  const field = name => row.querySelector('[data-field="' + name + '"]');
  field("path").value = dir.Path;
  field("enable").checked = dir.Enable;
  field("ignore").value = (dir.IgnoreNames || []).join("\n");
  const mapped = [dir.CollectionName, dir.CollectionID].filter(Boolean).join(" · ");
  row.querySelector("[data-collection]").textContent = mapped ? t("文集 · ", "Collection · ") + mapped : "";
  row.querySelector("[data-remove]").onclick = () => {
    row.remove();
    el("noFolders").hidden = el("folderList").childElementCount > 0;
  };
  el("folderList").append(row);
  el("noFolders").hidden = true;
  return field("path");
}

function directories() {
  return [...el("folderList").children].map(row => {
    const field = name => row.querySelector('[data-field="' + name + '"]');
    const path = field("path").value.trim();
    const prior = (saved.WatchDirs || []).find(d => d.Path === path) || {};
    const names = field("ignore").value.split(/\r?\n/).map(s => s.trim()).filter(Boolean);
    return {...prior, Path: path, Enable: field("enable").checked, IgnoreNames: names.length || prior.IgnoreNames ? names : null};
  });
}

async function load() {
  saved = await (await api("/config")).json();
  english = !saved.UILanguage.startsWith("zh");
  translate();
  el("enabled").checked = saved.Enabled;
  profiles = saved.Profiles.map(p => ({...p}));
  defaultID = saved.DefaultProfile;
  editProfile(profiles.find(p => p.ID === selected?.ID) || profiles.find(p => p.ID === defaultID) || profiles[0]);
  el("language").value = saved.Language;
  el("localURL").value = saved.LocalAPIURL;
  el("defaultCollection").value = saved.DefaultCollectionID;
  el("serverID").textContent = saved.ServerID || "—";
  el("authorization").textContent = saved.ZoteroAuthorized ? t("已授权", "Authorized") : t("待授权", "Awaiting authorization");
  el("tool").value = saved.PubMed.Tool;
  el("email").value = saved.PubMed.Email;
  el("pubTimeout").value = saved.PubMed.TimeoutSec;
  el("autoStart").checked = saved.System.AutoStart;
  el("autoVerified").checked = saved.System.AutoVerified;
  el("stableWait").value = saved.System.StableWaitMs;
  el("stablePoll").value = saved.System.StablePollMs;
  el("stableTimeout").value = saved.System.StableTimeoutMs;
  el("maxQueue").value = saved.System.MaxQueue;
  el("retention").value = saved.Index.RetentionDays;
  el("folderList").replaceChildren();
  el("noFolders").hidden = false;
  for (const dir of saved.WatchDirs || []) if (dir.Path) addFolder(dir);
  el("fields").disabled = false;
}

el("profileSelect").onchange = () => {
  captureProfile();
  editProfile(profiles.find(p => p.ID === el("profileSelect").value));
};
el("addProfile").onclick = () => {
  captureProfile();
  const useOpenAI = selected?.Provider !== "openai";
  const provider = useOpenAI ? "openai" : "deepseek";
  const ids = new Set([...saved.Profiles, ...profiles].map(p => p.ID));
  let id = provider;
  for (let n = 2; ids.has(id); n++) id = provider + "-" + n;
  const profile = {ID: id, Provider: provider,
    Model: useOpenAI ? "gpt-4o-mini" : "deepseek-flash", TimeoutSec: 30};
  profiles.push(profile);
  if (!defaultID) defaultID = profile.ID;
  editProfile(profile);
  el("provider").focus();
};
el("defaultProfile").onclick = () => {
  captureProfile();
  defaultID = selected.ID;
  profileList();
};
el("removeProfile").onclick = () => {
  profiles = profiles.filter(p => p.ID !== selected.ID);
  if (defaultID === selected.ID) defaultID = profiles[0]?.ID || "";
  editProfile(profiles.find(p => p.ID === defaultID));
};
el("profileEnabled").onchange = () => { captureProfile(); profileList(); };
el("provider").onchange = () => {
  const provider = el("provider").value;
  const original = originalProfile();
  const initial = provider === original?.Provider ? original.Model : provider === "openai" ? "gpt-4o-mini" : "deepseek-flash";
  models([initial], initial);
  el("key").value = "";
  el("clearKey").checked = false;
  invalidateProbe();
  hints();
  captureProfile();
  profileList();
};
el("getModels").onclick = () => probe(true);
el("openYaml").onclick = async () => {
  const button = el("openYaml");
  button.disabled = true;
  try {
    await api("/open-yaml", {});
    el("status").textContent = t("已用记事本打开 settings.yaml。", "Opened settings.yaml in Notepad.");
  } catch (error) {
    el("status").textContent = error.message;
  } finally {
    button.disabled = false;
  }
};
el("test").onclick = () => probe(false);
el("model").onchange = () => { invalidateProbe(); captureProfile(); profileList(); };
el("key").oninput = () => { el("clearKey").checked = false; invalidateProbe(); };
el("clearKey").onchange = () => { if (el("clearKey").checked) el("key").value = ""; invalidateProbe(); };
el("addFolder").onclick = () => addFolder().focus();

el("settings").onsubmit = async event => {
  event.preventDefault();
  captureProfile();
  const incomplete = profiles.find(p => !p.Model || !Number.isInteger(p.TimeoutSec) || p.TimeoutSec < 1);
  if (incomplete) {
    activate(el("tab-ai"));
    editProfile(incomplete);
    el(incomplete.Model ? "timeout" : "model").reportValidity();
    return;
  }
  const invalid = event.target.querySelector("input:invalid,select:invalid,textarea:invalid");
  if (invalid) {
    activate(el(invalid.closest('[role="tabpanel"]').getAttribute("aria-labelledby")));
    invalid.reportValidity();
    return;
  }
  const number = id => Number(el(id).value);
  const dirs = directories();
  const hadFolders = (saved.WatchDirs || []).some(d => d.Path);
  const draft = {
    Revision: saved.Revision, Enabled: el("enabled").checked, DefaultProfile: defaultID,
    Profiles: profiles.map(({modelList, ...p}) => p), Language: el("language").value,
    LocalAPIURL: el("localURL").value.trim(), DefaultCollectionID: el("defaultCollection").value.trim(),
    PubMed: {Tool: el("tool").value.trim(), Email: el("email").value.trim(), TimeoutSec: number("pubTimeout")},
    WatchDirs: dirs.length || hadFolders ? dirs : saved.WatchDirs,
    System: {AutoVerified: el("autoVerified").checked, AutoStart: el("autoStart").checked, StableWaitMs: number("stableWait"), StablePollMs: number("stablePoll"),
      StableTimeoutMs: number("stableTimeout"), MaxQueue: number("maxQueue")},
    Index: {RetentionDays: number("retention")}
  };
  el("fields").disabled = true;
  invalidateProbe();
  try {
    await api("/config", draft);
    await load();
    el("status").textContent = t("已保存", "Saved");
  } catch (error) {
    el("status").textContent = error.message;
  } finally {
    el("fields").disabled = false;
  }
};
el("settings").oninput = () => { el("status").textContent = ""; };
translate();
load().catch(error => { el("status").textContent = error.message; });
