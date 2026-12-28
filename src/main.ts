// Mcp and events are generated from the Go code by `mygo generate`.
import { Mcp, events, type CallResult, type PromptInfo, type ResourceInfo, type ToolInfo } from "./mygo";

const $ = <T extends HTMLElement>(sel: string) => document.querySelector<T>(sel)!;

// ---------------------------------------------------------------------------
// State

type Transport = "stdio" | "http" | "sse";

interface HistoryEntry {
  time: string;
  tool: string;
  durationMs: number;
  isError: boolean;
  result: CallResult | null;
  error: string;
}

const state = {
  transport: "stdio" as Transport,
  connected: false,
  tools: [] as ToolInfo[],
  resources: [] as ResourceInfo[],
  prompts: [] as PromptInfo[],
  history: [] as HistoryEntry[],
  selectedTool: null as ToolInfo | null,
  selectedResource: null as ResourceInfo | null,
  selectedPrompt: null as PromptInfo | null,
};

// ---------------------------------------------------------------------------
// Small helpers

function el<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  attrs: Partial<Record<string, string>> = {},
  ...children: (Node | string | null | undefined)[]
): HTMLElementTagNameMap[K] {
  const node = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) if (v != null) node.setAttribute(k, v);
  for (const c of children) if (c != null) node.append(typeof c === "string" ? document.createTextNode(c) : c);
  return node;
}

function show(node: HTMLElement, visible: boolean) {
  node.classList.toggle("hidden", !visible);
}

function fmtTime(d = new Date()) {
  return d.toLocaleTimeString([], { hour12: false });
}

function pretty(value: unknown): string {
  try {
    return JSON.stringify(value, null, 2) ?? "null";
  } catch {
    return String(value);
  }
}

function addLog(line: string) {
  const li = el("li", { class: "log-line" }, `${fmtTime()}  ${line}`);
  const list = $("#log-list");
  list.prepend(li);
  while (list.children.length > 500) list.lastChild?.remove();
}

// ---------------------------------------------------------------------------
// Connection

// Parse the headers textarea. Accepts both ASCII ":" and full-width "："
// separators; lines that match neither are reported in `bad` so the caller
// can warn instead of silently dropping them.
function parseHeaders(): { headers: Record<string, string>; bad: string[] } {
  const headers: Record<string, string> = {};
  const bad: string[] = [];
  for (const raw of $<HTMLTextAreaElement>("#http-headers").value.split("\n")) {
    const line = raw.trim();
    if (!line) continue;
    const idxs = [line.indexOf(":"), line.indexOf("：")].filter((i) => i >= 0);
    if (idxs.length > 0) {
      const idx = Math.min(...idxs);
      headers[line.slice(0, idx).trim()] = line.slice(idx + 1).trim();
    } else {
      bad.push(line);
    }
  }
  return { headers, bad };
}

function currentConfig() {
  if (state.transport === "stdio") {
    return {
      transport: state.transport,
      command: $<HTMLInputElement>("#stdio-command").value.trim(),
      args: $<HTMLInputElement>("#stdio-args").value.trim().split(/\s+/).filter(Boolean),
      env: $<HTMLTextAreaElement>("#stdio-env").value.split("\n").map((l) => l.trim()).filter(Boolean),
    };
  }
  return {
    transport: state.transport,
    url: $<HTMLInputElement>("#http-url").value.trim(),
    headers: parseHeaders().headers,
    probeIntervalSec: Number($<HTMLSelectElement>("#probe-interval").value) || 0,
  };
}

function saveConfig() {
  localStorage.setItem("mcp.config", JSON.stringify(currentConfig()));
}

function loadConfig() {
  try {
    const saved = JSON.parse(localStorage.getItem("mcp.config") ?? "null");
    if (!saved) return;
    if (saved.transport === "stdio" || saved.transport === "http" || saved.transport === "sse") {
      setTransport(saved.transport);
    }
    if (saved.command) $<HTMLInputElement>("#stdio-command").value = saved.command;
    if (Array.isArray(saved.args)) $<HTMLInputElement>("#stdio-args").value = saved.args.join(" ");
    if (Array.isArray(saved.env)) $<HTMLTextAreaElement>("#stdio-env").value = saved.env.join("\n");
    if (saved.url) $<HTMLInputElement>("#http-url").value = saved.url;
    if (saved.headers && typeof saved.headers === "object") {
      $<HTMLTextAreaElement>("#http-headers").value = Object.entries(saved.headers)
        .map(([k, v]) => `${k}: ${v}`)
        .join("\n");
    }
    if (typeof saved.probeIntervalSec === "number" && [0, 30, 60].includes(saved.probeIntervalSec)) {
      $<HTMLSelectElement>("#probe-interval").value = String(saved.probeIntervalSec);
    }
  } catch {
    /* ignore bad saved state */
  }
}

function setTransport(t: Transport) {
  state.transport = t;
  for (const btn of document.querySelectorAll<HTMLButtonElement>("#transport-seg button")) {
    btn.classList.toggle("active", btn.dataset.transport === t);
  }
  show($("#fields-stdio"), t === "stdio");
  show($("#fields-http"), t !== "stdio");
}

function setConnected(info: { name: string; version: string; protocolVersion: string; instructions?: string; transport: string; connectedAt: string } | null) {
  state.connected = info != null;
  const badge = $("#conn-badge");
  badge.textContent = info ? "connected" : "disconnected";
  badge.classList.toggle("off", !info);
  badge.classList.toggle("on", !!info);
  $<HTMLButtonElement>("#connect-btn").disabled = !!info;
  $<HTMLButtonElement>("#disconnect-btn").disabled = !info;
  $<HTMLButtonElement>("#refresh-tools-btn").disabled = !info;
  // Header changes only take effect on the next connect; say so while a
  // session is live.
  show($("#headers-note"), info != null && state.transport !== "stdio");

  const card = $("#server-card");
  card.classList.toggle("muted-card", !info);
  if (info) {
    card.replaceChildren(
      el("p", { class: "server-name" }, `${info.name} `),
      (() => {
        const p = el("p", { class: "kv" });
        p.append(el("span", {}, "version "), el("code", {}, info.version));
        return p;
      })(),
      el("p", { class: "kv" }, el("span", {}, "protocol "), el("code", {}, info.protocolVersion)),
      el("p", { class: "kv" }, el("span", {}, "transport "), el("code", {}, info.transport)),
      el("p", { class: "kv" }, el("span", {}, "since "), el("code", {}, info.connectedAt.replace("T", " ").replace(/[+-]\d\d:\d\d$/, ""))),
      ...(info.instructions ? [el("p", { class: "instructions" }, info.instructions)] : []),
    );
  } else {
    card.replaceChildren(el("p", { class: "muted" }, "Not connected."));
  }
}

async function connect() {
  const cfg = currentConfig();
  saveConfig();
  // Headers are captured at connect time: log what was parsed so a bad line
  // (or a header added while already connected) is visible instead of silent.
  if (cfg.transport !== "stdio") {
    const { headers, bad } = parseHeaders();
    const names = Object.keys(headers);
    addLog(names.length > 0 ? `sending custom headers: ${names.join(", ")}` : "no custom headers parsed");
    for (const line of bad) addLog(`ignored header line (expected "Header: Value"): ${line}`);
    addLog(cfg.probeIntervalSec > 0 ? `liveness probe: tools/list every ${cfg.probeIntervalSec}s` : "liveness probe: off");
  }
  const errBox = $("#connect-error");
  show(errBox, false);
  const btn = $<HTMLButtonElement>("#connect-btn");
  btn.disabled = true;
  btn.textContent = "Connecting…";
  try {
    const info = await Mcp.connect(cfg);
    addLog(`connected to ${info?.name} ${info?.version} (${info?.transport})`);
    setConnected(info);
    await refreshAll();
  } catch (err) {
    show(errBox, true);
    errBox.textContent = String(err instanceof Error ? err.message : err);
    addLog(`connect failed: ${errBox.textContent}`);
    setConnected(await Mcp.status());
  } finally {
    btn.textContent = "Connect";
    btn.disabled = state.connected;
  }
}

async function disconnect() {
  try {
    await Mcp.disconnect();
    addLog("disconnected");
  } catch (err) {
    addLog(`disconnect failed: ${String(err)}`);
  }
  clearLists();
}

// Clear the fetched lists and flip the UI to disconnected (used by both the
// manual disconnect and the watch loop's statusChanged(null) on connection
// loss).
function clearLists() {
  state.tools = [];
  state.resources = [];
  state.prompts = [];
  state.selectedTool = state.selectedResource = state.selectedPrompt = null;
  setConnected(null);
  $("#tab-count-tools").textContent = "";
  $("#tab-count-resources").textContent = "";
  $("#tab-count-prompts").textContent = "";
  renderTools();
  renderResources();
  renderPrompts();
}

// ---------------------------------------------------------------------------
// Tabs

function setTab(name: string) {
  for (const btn of document.querySelectorAll<HTMLButtonElement>("#tabs button")) {
    btn.classList.toggle("active", btn.dataset.tab === name);
  }
  for (const pane of document.querySelectorAll<HTMLElement>(".tab-pane")) {
    pane.classList.toggle("active", pane.id === `pane-${name}`);
  }
}

// ---------------------------------------------------------------------------
// Tools

async function refreshTools() {
  if (!state.connected) return;
  try {
    state.tools = await Mcp.listTools();
    $("#tab-count-tools").textContent = String(state.tools.length);
    renderTools();
  } catch (err) {
    addLog(`listTools failed: ${String(err)}`);
  }
}

function renderTools() {
  const filter = $<HTMLInputElement>("#tool-search").value.trim().toLowerCase();
  const list = $("#tool-list");
  list.replaceChildren();
  const tools = state.tools.filter(
    (t) => !filter || t.name.toLowerCase().includes(filter) || (t.description ?? "").toLowerCase().includes(filter),
  );
  if (tools.length === 0) {
    list.append(el("li", { class: "empty" }, state.connected ? "No tools." : "Not connected."));
  }
  for (const tool of tools) {
    const li = el(
      "li",
      { class: "item", role: "button", tabindex: "0", "data-tool-name": tool.name },
      el("span", { class: "item-title" }, tool.title || tool.name),
      tool.description ? el("span", { class: "item-sub" }, tool.description) : null,
    );
    const select = () => {
      state.selectedTool = tool;
      for (const other of list.children) other.classList.toggle("selected", other === li);
      renderToolDetail(tool);
    };
    li.addEventListener("click", select);
    li.addEventListener("keydown", (e) => {
      if (e.key === "Enter" || e.key === " ") {
        e.preventDefault();
        select();
      }
    });
    list.append(li);
  }
}

/** Build a form input for one JSON-schema property. */
function schemaField(name: string, prop: Record<string, unknown>, required: boolean): HTMLElement {
  const type = Array.isArray(prop.type) ? String(prop.type[0]) : String(prop.type ?? "string");
  const desc = prop.description ? String(prop.description) : "";
  const label = el("label", {}, name, required ? el("span", { class: "req" }, " *") : null);
  if (desc) label.append(el("span", { class: "hint" }, desc));

  let input: HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement;
  const enumVals = Array.isArray(prop.enum) ? prop.enum.map(String) : [];
  if (enumVals.length > 0) {
    const select = el("select", {}) as HTMLSelectElement;
    select.append(el("option", { value: "" }, "—"));
    for (const v of enumVals) select.append(el("option", { value: v }, v));
    if (prop.default != null) select.value = String(prop.default);
    input = select;
  } else if (type === "boolean") {
    // A tri-state select: unchecked booleans must be expressible as false.
    const select = el("select", {}) as HTMLSelectElement;
    select.append(el("option", { value: "" }, "—"), el("option", { value: "true" }, "true"), el("option", { value: "false" }, "false"));
    if (prop.default === true) select.value = "true";
    else if (prop.default === false) select.value = "false";
    input = select;
  } else if (type === "number" || type === "integer") {
    input = el("input", { type: "number", step: type === "integer" ? "1" : "any", autocomplete: "off" }) as HTMLInputElement;
    if (prop.default != null) (input as HTMLInputElement).value = String(prop.default);
  } else if (type === "object" || type === "array") {
    const ta = el("textarea", { rows: "3", spellcheck: "false", placeholder: type === "array" ? "[…]" : "{…}" }) as HTMLTextAreaElement;
    if (prop.default != null) ta.value = pretty(prop.default);
    input = ta;
  } else {
    input = el("input", { type: "text", autocomplete: "off", spellcheck: "false" }) as HTMLInputElement;
    if (prop.default != null) (input as HTMLInputElement).value = String(prop.default);
  }
  input.dataset.propName = name;
  input.dataset.propType = type;
  const wrap = el("div", { class: "field" }, label, input);
  return wrap;
}

function renderToolDetail(tool: ToolInfo) {
  const detail = $("#tool-detail");
  detail.replaceChildren();

  const head = el("header", { class: "detail-head" }, el("h3", {}, tool.title || tool.name));
  if (tool.name !== tool.title) head.append(el("p", { class: "muted mono" }, tool.name));
  if (tool.description) head.append(el("p", { class: "desc" }, tool.description));
  detail.append(head);

  const schema = tool.inputSchema ?? {};
  const props = (schema.properties ?? {}) as Record<string, Record<string, unknown>>;
  const required = new Set((schema.required ?? []) as string[]);

  const form = el("form", { id: "tool-form" }) as HTMLFormElement;
  const propNames = Object.keys(props);
  if (propNames.length === 0) {
    form.append(el("p", { class: "muted" }, "This tool takes no arguments."));
  } else {
    for (const name of propNames) form.append(schemaField(name, props[name] ?? {}, required.has(name)));
  }
  const runBtn = el("button", { type: "submit", class: "primary" }, "Run tool");
  form.append(runBtn);
  const formErr = el("p", { class: "error hidden" });
  form.append(formErr);

  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    show(formErr, false);
    // Required arguments must be filled in before the call is sent.
    for (const name of required) {
      const input = form.querySelector<HTMLElement>(`[data-prop-name="${CSS.escape(name)}"]`);
      if (input instanceof HTMLInputElement && input.type === "checkbox") continue; // booleans are selects now
      const value = (input as HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement | undefined)?.value?.trim();
      if (!value) {
        show(formErr, true);
        formErr.textContent = `Argument "${name}" is required.`;
        (input as HTMLElement | undefined)?.focus();
        return;
      }
    }
    // Assemble the arguments as raw JSON by hand: numbers are copied
    // verbatim from the field text so large integers keep every digit
    // (Number() would round past 2^53).
    const parts: string[] = [];
    for (const input of form.querySelectorAll<HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement>("[data-prop-name]")) {
      const name = input.dataset.propName!;
      const type = input.dataset.propType!;
      if (input instanceof HTMLInputElement && input.type === "checkbox") {
        if (input.checked) parts.push(`${JSON.stringify(name)}:true`);
        continue;
      }
      const raw = input.value.trim();
      if (raw === "") continue; // omit empty
      if (type === "boolean") {
        parts.push(`${JSON.stringify(name)}:${raw}`);
      } else if (type === "number" || type === "integer") {
        if (!/^-?(\d+(\.\d+)?|\.\d+)([eE][+-]?\d+)?$/.test(raw)) {
          show(formErr, true);
          formErr.textContent = `"${name}" is not a number.`;
          return;
        }
        parts.push(`${JSON.stringify(name)}:${raw}`);
      } else if (type === "object" || type === "array") {
        try {
          JSON.parse(raw);
        } catch {
          show(formErr, true);
          formErr.textContent = `"${name}" is not valid JSON.`;
          return;
        }
        parts.push(`${JSON.stringify(name)}:${raw}`);
      } else {
        parts.push(`${JSON.stringify(name)}:${JSON.stringify(raw)}`);
      }
    }
    const argsJSON = parts.length ? `{${parts.join(",")}}` : "";
    runBtn.disabled = true;
    runBtn.textContent = "Running…";
    try {
      const result = await Mcp.callTool(tool.name, argsJSON);
      addHistory(tool.name, result, "");
      renderCallResult(result);
    } catch (err) {
      const msg = String(err instanceof Error ? err.message : err);
      addHistory(tool.name, null, msg);
      renderCallError(msg);
    } finally {
      runBtn.disabled = false;
      runBtn.textContent = "Run tool";
    }
  });

  detail.append(el("section", { class: "detail-section" }, el("h4", {}, "Arguments"), form));

  const resultSection = el("section", { class: "detail-section" }, el("h4", {}, "Result"));
  resultSection.append(el("div", { id: "tool-result", class: "result" }, el("p", { class: "muted" }, "Not run yet.")));
  detail.append(resultSection);
}

function contentNode(c: { type: string; text?: string; mimeType?: string; uri?: string; data?: string }): HTMLElement {
  switch (c.type) {
    case "text":
      return el("pre", { class: "content-text" }, c.text ?? "");
    case "image":
      if (c.data && c.mimeType?.startsWith("image/")) {
        const img = el("img", { class: "content-image", alt: c.uri ?? "tool image" }) as HTMLImageElement;
        img.src = `data:${c.mimeType};base64,${c.data}`;
        return img;
      }
      return el("p", { class: "muted mono" }, `[image ${c.mimeType ?? ""} ${c.data?.length ?? 0} bytes]`);
    case "audio":
      if (c.data && c.mimeType?.startsWith("audio/")) {
        const a = el("audio", { controls: "" }) as HTMLAudioElement;
        a.src = `data:${c.mimeType};base64,${c.data}`;
        return a;
      }
      return el("p", { class: "muted mono" }, `[audio ${c.mimeType ?? ""}]`);
    case "resource":
    case "resource_link": {
      if (c.data && c.mimeType?.startsWith("image/")) {
        const img = el("img", { class: "content-image", alt: c.uri ?? "embedded image" }) as HTMLImageElement;
        img.src = `data:${c.mimeType};base64,${c.data}`;
        return img;
      }
      if (c.data && c.mimeType?.startsWith("audio/")) {
        const a = el("audio", { controls: "" }) as HTMLAudioElement;
        a.src = `data:${c.mimeType};base64,${c.data}`;
        return a;
      }
      return el("pre", { class: "content-text" }, c.text ?? c.uri ?? "");
    }
    default:
      return el("pre", { class: "content-text" }, c.text ?? pretty(c));
  }
}

function renderCallResult(result: CallResult | null) {
  const box = $("#tool-result");
  if (!box) return;
  if (!result) {
    box.replaceChildren(el("p", { class: "muted" }, "No result."));
    return;
  }
  const head = el(
    "p",
    { class: result.isError ? "result-head err" : "result-head ok" },
    `${result.isError ? "error" : "ok"} · ${result.durationMs} ms`,
  );
  const blocks = el("div", { class: "content-blocks" });
  if (result.content.length === 0) {
    blocks.append(el("p", { class: "muted" }, "No content."));
  } else {
    for (const c of result.content) blocks.append(contentNode(c));
  }
  const details = el("details", {}, el("summary", {}, "Raw JSON"));
  details.append(el("pre", { class: "raw-json" }, result.raw || pretty(result.structured ?? null)));
  const parts: Node[] = [head, blocks];
  if (result.structured != null) parts.push(el("pre", { class: "raw-json" }, pretty(result.structured)));
  parts.push(details);
  box.replaceChildren(...parts);
}

function renderCallError(msg: string) {
  const box = $("#tool-result");
  if (!box) return;
  box.replaceChildren(el("p", { class: "error" }, msg));
}

// ---------------------------------------------------------------------------
// Resources

async function refreshResources() {
  if (!state.connected) return;
  try {
    state.resources = await Mcp.listResources();
    $("#tab-count-resources").textContent = String(state.resources.length);
    renderResources();
  } catch (err) {
    addLog(`listResources failed: ${String(err)}`);
  }
}

function renderResources() {
  const filter = $<HTMLInputElement>("#resource-search").value.trim().toLowerCase();
  const list = $("#resource-list");
  list.replaceChildren();
  const items = state.resources.filter(
    (r) => !filter || r.name.toLowerCase().includes(filter) || r.uri.toLowerCase().includes(filter),
  );
  if (items.length === 0) {
    list.append(el("li", { class: "empty" }, state.connected ? "No resources." : "Not connected."));
  }
  for (const res of items) {
    const li = el(
      "li",
      { class: "item", role: "button", tabindex: "0" },
      el("span", { class: "item-title" }, res.name),
      el("span", { class: "item-sub mono" }, res.uri),
    );
    const select = async () => {
      for (const other of list.children) other.classList.toggle("selected", other === li);
      await readResource(res);
    };
    li.addEventListener("click", select);
    li.addEventListener("keydown", (e) => {
      if (e.key === "Enter" || e.key === " ") {
        e.preventDefault();
        void select();
      }
    });
    list.append(li);
  }
}

async function readResource(res: ResourceInfo) {
  const header = el(
    "header",
    { class: "detail-head" },
    el("h3", {}, res.name),
    el("p", { class: "muted mono" }, res.uri),
    res.description ? el("p", { class: "desc" }, res.description) : null,
  );
  const detail = $("#resource-detail");
  detail.replaceChildren(header, el("p", { class: "muted" }, "Reading…"));
  try {
    const result = await Mcp.readResource(res.uri);
    const box = el("div", { class: "detail-section" });
    for (const c of result?.contents ?? []) {
      if (c.text != null) {
        box.append(el("p", { class: "kv" }, el("span", {}, `${c.uri} `), el("code", {}, c.mimeType ?? "text")));
        box.append(el("pre", { class: "content-text" }, c.text));
      } else if (c.blob) {
        box.append(el("p", { class: "kv" }, el("span", {}, `${c.uri} `), el("code", {}, `${c.mimeType ?? "blob"} · ${Math.round((c.blob.length * 3) / 4)} bytes`)));
        if (c.mimeType?.startsWith("image/")) {
          const img = el("img", { class: "content-image", alt: res.name }) as HTMLImageElement;
          img.src = `data:${c.mimeType};base64,${c.blob}`;
          box.append(img);
        }
      }
    }
    if (box.children.length === 0) box.append(el("p", { class: "muted" }, "Empty contents."));
    detail.replaceChildren(header, box);
  } catch (err) {
    detail.replaceChildren(header, el("p", { class: "error" }, String(err instanceof Error ? err.message : err)));
  }
}

// ---------------------------------------------------------------------------
// Prompts

async function refreshPrompts() {
  if (!state.connected) return;
  try {
    state.prompts = await Mcp.listPrompts();
    $("#tab-count-prompts").textContent = String(state.prompts.length);
    renderPrompts();
  } catch (err) {
    addLog(`listPrompts failed: ${String(err)}`);
  }
}

function renderPrompts() {
  const filter = $<HTMLInputElement>("#prompt-search").value.trim().toLowerCase();
  const list = $("#prompt-list");
  list.replaceChildren();
  const items = state.prompts.filter((p) => !filter || p.name.toLowerCase().includes(filter));
  if (items.length === 0) {
    list.append(el("li", { class: "empty" }, state.connected ? "No prompts." : "Not connected."));
  }
  for (const prompt of items) {
    const li = el(
      "li",
      { class: "item", role: "button", tabindex: "0" },
      el("span", { class: "item-title" }, prompt.title || prompt.name),
      prompt.description ? el("span", { class: "item-sub" }, prompt.description) : null,
    );
    const select = () => {
      state.selectedPrompt = prompt;
      for (const other of list.children) other.classList.toggle("selected", other === li);
      renderPromptDetail(prompt);
    };
    li.addEventListener("click", select);
    li.addEventListener("keydown", (e) => {
      if (e.key === "Enter" || e.key === " ") {
        e.preventDefault();
        select();
      }
    });
    list.append(li);
  }
}

function renderPromptDetail(prompt: PromptInfo) {
  const detail = $("#prompt-detail");
  detail.replaceChildren(
    el(
      "header",
      { class: "detail-head" },
      el("h3", {}, prompt.title || prompt.name),
      prompt.name !== prompt.title ? el("p", { class: "muted mono" }, prompt.name) : null,
      prompt.description ? el("p", { class: "desc" }, prompt.description) : null,
    ),
  );

  const form = el("form", { id: "prompt-form" }) as HTMLFormElement;
  if ((prompt.arguments ?? []).length === 0) {
    form.append(el("p", { class: "muted" }, "This prompt takes no arguments."));
  } else {
    for (const arg of prompt.arguments ?? []) {
      const label = el("label", {}, arg.name, arg.required ? el("span", { class: "req" }, " *") : null);
      if (arg.description) label.append(el("span", { class: "hint" }, arg.description));
      const input = el("input", { type: "text", autocomplete: "off", spellcheck: "false", "data-arg-name": arg.name }) as HTMLInputElement;
      form.append(el("div", { class: "field" }, label, input));
    }
  }
  form.append(el("button", { type: "submit", class: "primary" }, "Get prompt"));
  const out = el("div", { class: "detail-section" }, el("h4", {}, "Messages"));
  out.append(el("p", { class: "muted" }, "Not rendered yet."));

  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    const args: Record<string, string> = {};
    for (const input of form.querySelectorAll<HTMLInputElement>("[data-arg-name]")) {
      if (input.value.trim() !== "") args[input.dataset.argName!] = input.value.trim();
    }
    // Required prompt arguments must be filled in before rendering.
    for (const arg of prompt.arguments ?? []) {
      if (arg.required && !args[arg.name]) {
        out.replaceChildren(el("h4", {}, "Messages"), el("p", { class: "error" }, `Argument "${arg.name}" is required.`));
        form.querySelector<HTMLElement>(`[data-arg-name="${CSS.escape(arg.name)}"]`)?.focus();
        return;
      }
    }
    out.replaceChildren(el("h4", {}, "Messages"), el("p", { class: "muted" }, "Rendering…"));
    try {
      const messages = await Mcp.getPrompt(prompt.name, Object.keys(args).length ? JSON.stringify(args) : "");
      out.replaceChildren(el("h4", {}, "Messages"));
      if ((messages ?? []).length === 0) {
        out.append(el("p", { class: "muted" }, "No messages."));
      }
      for (const msg of messages ?? []) {
        out.append(el("p", { class: "role" }, msg.role));
        out.append(contentNode(msg.content));
      }
    } catch (err) {
      out.replaceChildren(el("h4", {}, "Messages"), el("p", { class: "error" }, String(err instanceof Error ? err.message : err)));
    }
  });

  detail.append(el("section", { class: "detail-section" }, el("h4", {}, "Arguments"), form), out);
}

// ---------------------------------------------------------------------------
// History

function addHistory(tool: string, result: CallResult | null, error: string) {
  state.history.unshift({
    time: fmtTime(),
    tool,
    durationMs: result?.durationMs ?? 0,
    isError: result?.isError ?? true,
    result,
    error,
  });
  $("#tab-count-history").textContent = String(state.history.length);
  renderHistory();
}

function renderHistory() {
  const list = $("#history-list");
  list.replaceChildren();
  if (state.history.length === 0) {
    list.append(el("li", { class: "empty" }, "No tool calls yet."));
  }
  for (const h of state.history) {
    const li = el(
      "li",
      { class: "item history-item" },
      el("span", { class: "item-title mono" }, h.tool),
      el(
        "span",
        { class: "item-sub" },
        `${h.time} · ${h.error ? "failed" : h.isError ? "error" : "ok"} · ${h.durationMs} ms`,
      ),
    );
    li.addEventListener("click", () => {
      setTab("tools");
      const tool = state.tools.find((t) => t.name === h.tool);
      if (tool) {
        state.selectedTool = tool;
        renderToolDetail(tool);
        for (const other of $("#tool-list").children) {
          other.classList.toggle("selected", (other as HTMLElement).dataset?.toolName === tool.name);
        }
      } else {
        // The tool is no longer listed (list changed or disconnected):
        // show the recorded result under a plain header.
        state.selectedTool = null;
        const detail = $("#tool-detail");
        detail.replaceChildren(
          el("header", { class: "detail-head" }, el("h3", { class: "mono" }, h.tool), el("p", { class: "muted" }, "recorded result — the tool is not in the current list")),
          el("section", { class: "detail-section" }, el("h4", {}, "Result"), el("div", { id: "tool-result", class: "result" })),
        );
      }
      if (h.result) renderCallResult(h.result);
      else renderCallError(h.error);
    });
    list.append(li);
  }
}

// ---------------------------------------------------------------------------
// Refresh & events

async function refreshAll() {
  await Promise.all([refreshTools(), refreshResources(), refreshPrompts()]);
}

// ---------------------------------------------------------------------------
// Wire up

for (const btn of document.querySelectorAll<HTMLButtonElement>("#transport-seg button")) {
  btn.addEventListener("click", () => setTransport((btn.dataset.transport ?? "stdio") as Transport));
}

for (const btn of document.querySelectorAll<HTMLButtonElement>("#tabs button")) {
  btn.addEventListener("click", () => setTab(btn.dataset.tab ?? "tools"));
}

$("#connect-form").addEventListener("submit", (e) => {
  e.preventDefault();
  void connect();
});
$("#disconnect-btn").addEventListener("click", () => void disconnect());
$("#refresh-tools-btn").addEventListener("click", () => {
  addLog("refreshing tool list");
  void refreshTools();
});

$("#tool-search").addEventListener("input", renderTools);
$("#resource-search").addEventListener("input", renderResources);
$("#prompt-search").addEventListener("input", renderPrompts);
$("#tools-refresh").addEventListener("click", () => void refreshTools());
$("#resources-refresh").addEventListener("click", () => void refreshResources());
$("#prompts-refresh").addEventListener("click", () => void refreshPrompts());
$("#history-clear").addEventListener("click", () => {
  state.history = [];
  $("#tab-count-history").textContent = "";
  renderHistory();
});
$("#log-clear").addEventListener("click", () => {
  $("#log-list").replaceChildren();
});

events.toolsChanged.on(() => {
  addLog("server: tool list changed");
  void refreshTools();
});
events.resourcesChanged.on(() => {
  addLog("server: resource list changed");
  void refreshResources();
});
events.promptsChanged.on(() => {
  addLog("server: prompt list changed");
  void refreshPrompts();
});
events.serverLog.on((line) => addLog(`server: ${line}`));
// The watch loop reconnected after the server went away (restart), or gave
// up (stdio server exited). Refresh everything on reconnect.
events.statusChanged.on((info) => {
  if (info) {
    addLog(`auto-reconnected to ${info.name} ${info.version}`);
    setConnected(info);
    void refreshAll();
  } else {
    addLog("connection lost");
    clearLists();
  }
});

// Boot: restore the saved config and whatever session state Go still has.
loadConfig();
const status = await Mcp.status();
if (status) {
  setConnected(status);
  await refreshAll();
} else {
  setConnected(null);
}
addLog("ready");
