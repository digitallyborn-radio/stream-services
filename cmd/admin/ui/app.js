// The station manager. Pages are drawn from the address after "#", so that the
// browser's back button works: "#/", "#/new", "#/station/<id>" and "#/file".

const PREVIEW_DELAY_MS = 400;
const SUGGEST_DELAY_MS = 150;
const REFRESH_MS = 15_000;
const NOTICE_MS = 5_000;

const page = document.getElementById("page");
const notice = document.getElementById("notice");

let unsaved = () => false; // whether leaving the page would lose something
let shownAddress = location.hash;
let leave = () => {}; // stops what the current page has running

// el builds an element. Text is always added as text, never as HTML, because
// names come from the tags of music files.
function el(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  for (const [name, value] of Object.entries(props)) {
    if (name.startsWith("on")) node.addEventListener(name.slice(2), value);
    else if (name in node && !name.startsWith("aria")) node[name] = value;
    else node.setAttribute(name, value);
  }
  node.append(...children.filter((child) => child !== null));
  return node;
}

class RequestError extends Error {
  constructor(status, message) {
    super(message);
    this.status = status;
  }
}

async function request(method, url, body, signal) {
  let response;
  try {
    response = await fetch(url, { method, signal, body: body && JSON.stringify(body) });
  } catch (error) {
    if (error.name === "AbortError") throw error;
    throw new RequestError(0, "The admin site can't be reached. Check your connection.");
  }
  const isJSON = response.headers.get("Content-Type")?.startsWith("application/json");
  const reply = isJSON ? await response.json() : await response.text();
  if (!response.ok) throw new RequestError(response.status, reply.error ?? (reply || response.statusText));
  return reply;
}

let noticeTimer;
function say(text) {
  notice.textContent = text;
  clearTimeout(noticeTimer);
  noticeTimer = setTimeout(() => { notice.textContent = ""; }, NOTICE_MS);
}

const number = (n) => n.toLocaleString();
const plural = (n, word) => `${number(n)} ${word}${n === 1 ? "" : "s"}`;

function warning(...children) {
  return el("div", { className: "warning", role: "alert" }, ...children);
}

function brokenFile(error) {
  return warning(
    el("p", {}, el("strong", {}, "The station file has a mistake in it: "), error),
    el("p", {}, "Stations keep playing from the last version that worked, but changes are on hold until this is fixed. ",
      el("a", { href: "#/file" }, "Fix the station file")),
  );
}

// ---- Station list ----

const fieldNames = { genre: "Genre", artist: "Artist", album: "Album", title: "Title", path: "Folder" };

function describeRule(rule) {
  const parts = Object.keys(fieldNames).filter((f) => rule[f]?.length).map((f) => rule[f].join(", "));
  if (rule.from_year || rule.to_year) parts.push(`${rule.from_year || "up"}–${rule.to_year || "now"}`.replace("up–", "up to "));
  return parts.join(" · ");
}

function describe(station) {
  const folder = station.tracks_dir && station.tracks_dir !== "." ? `Folder ${station.tracks_dir}` : "";
  const rules = (station.include ?? []).map(describeRule).join(", or ");
  const without = (station.exclude ?? []).map(describeRule).join(", ");
  return [[folder, rules].filter(Boolean).join(": ") || "The whole library", without && `without ${without}`].filter(Boolean).join(", ");
}

async function listPage(signal) {
  const box = el("div");
  const draw = async () => {
    const { stations, error } = await request("GET", "api/stations", null, signal);
    const rows = stations.map(({ station, on_air: onAir, now_playing: track }) => {
      const state = station.disabled ? "Turned off" : onAir ? "On air" : "Not on air";
      return el("li", {}, el("a", { href: `#/station/${station.id}` },
        el("strong", {}, station.name),
        el("span", { className: "plays small muted" }, describe(station),
          ...(track ? [el("br"), `Now playing: ${[track.title, track.artist].filter(Boolean).join(" by ")}`] : [])),
        el("span", { className: "small" }, state)));
    });
    const contents = [error ? brokenFile(error) : null];
    if (rows.length) contents.push(el("ul", { className: "stations" }, ...rows));
    else if (!error) contents.push(el("p", {}, "There are no stations yet."));
    // Redrawing would take the focus away from someone using the keyboard.
    if (box.contains(document.activeElement)) return;
    box.replaceChildren(...contents.filter(Boolean));
  };
  await draw();
  page.replaceChildren(
    el("div", { className: "title" }, el("h1", {}, "Stations"), el("a", { className: "button primary", href: "#/new" }, "New station")),
    box);
  const timer = setInterval(() => draw().catch(() => {}), REFRESH_MS);
  signal.addEventListener("abort", () => clearInterval(timer));
}

// ---- Fields with suggestions ----

let nextID = 0;

// suggestions adds a list of names from the library to an input.
function suggestions(input, field, folder, choose) {
  const list = el("ul", { className: "options", id: `options-${nextID++}`, role: "listbox", hidden: true });
  let active = -1;
  let timer;
  let pending = new AbortController();
  for (const [name, value] of Object.entries({ role: "combobox", autocomplete: "off", "aria-expanded": "false", "aria-controls": list.id, "aria-autocomplete": "list" })) {
    input.setAttribute(name, value);
  }
  const close = () => {
    clearTimeout(timer);
    pending.abort();
    list.hidden = true;
    active = -1;
    input.setAttribute("aria-expanded", "false");
    input.removeAttribute("aria-activedescendant");
  };
  const highlight = (index) => {
    active = index;
    [...list.children].forEach((option, i) => option.setAttribute("aria-selected", i === index));
    list.children[index].scrollIntoView({ block: "nearest" });
    input.setAttribute("aria-activedescendant", list.children[index].id);
  };
  const open = () => {
    clearTimeout(timer);
    timer = setTimeout(async () => {
      pending.abort();
      pending = new AbortController();
      const query = new URLSearchParams({ q: input.value, folder: folder() });
      let values;
      try {
        values = await request("GET", `api/suggest/${field}?${query}`, null, pending.signal);
      } catch {
        return; // suggestions are a convenience, and the preview reports real problems
      }
      if (document.activeElement !== input) return;
      active = -1;
      input.removeAttribute("aria-activedescendant");
      list.replaceChildren(...values.map((v, i) => el("li", {
        id: `${list.id}-${i}`,
        role: "option",
        "aria-selected": "false",
        // Before the input loses its focus, which would close the list.
        onmousedown: (event) => { event.preventDefault(); close(); choose(v.name); },
      }, el("span", {}, v.name), el("span", { className: "small muted" }, number(v.tracks)))));
      list.hidden = values.length === 0;
      input.setAttribute("aria-expanded", String(!list.hidden));
    }, SUGGEST_DELAY_MS);
  };
  input.addEventListener("focus", open);
  input.addEventListener("input", open);
  input.addEventListener("blur", close);
  input.addEventListener("keydown", (event) => {
    const count = list.hidden ? 0 : list.children.length;
    if (event.key === "ArrowDown" && !count) open();
    else if (event.key === "ArrowDown") highlight((active + 1) % count);
    else if (event.key === "ArrowUp" && count) highlight((active - 1 + count) % count);
    else if (event.key === "Escape" && count) close();
    else if (event.key === "Enter" && active >= 0) {
      const name = list.children[active].firstChild.textContent;
      close();
      choose(name);
    } else return;
    event.preventDefault();
    event.stopImmediatePropagation();
  });
  return list;
}

// chips edits a list of names, such as the genres in a rule.
function chips(rule, field, folder, changed) {
  const box = el("div", { className: "chips" });
  const input = el("input", { id: `field-${nextID++}` });
  const add = (name) => {
    name = name.trim();
    input.value = "";
    if (!name || rule[field]?.includes(name)) return;
    rule[field] = [...(rule[field] ?? []), name];
    draw();
    changed();
  };
  const remove = (name) => {
    rule[field] = rule[field].filter((n) => n !== name);
    if (!rule[field].length) delete rule[field];
    draw();
    changed();
    input.focus();
  };
  const list = suggestions(input, field, folder, add);
  input.addEventListener("keydown", (event) => {
    if (event.key === "Enter") {
      event.preventDefault();
      add(input.value);
    } else if (event.key === "Backspace" && !input.value && rule[field]?.length) {
      remove(rule[field].at(-1));
    }
  });
  input.addEventListener("blur", () => add(input.value));
  const draw = () => {
    for (const old of box.querySelectorAll(".chip")) old.remove();
    box.prepend(...(rule[field] ?? []).map((name) => el("span", { className: "chip" },
      el("span", {}, name),
      el("button", { type: "button", "aria-label": `Remove ${name}`, onclick: () => remove(name) }, "×"))));
  };
  box.append(input, list);
  draw();
  return el("div", { className: "row" }, el("label", { htmlFor: input.id }, fieldNames[field]), box);
}

function years(rule, changed) {
  const input = (key, label) => el("input", {
    type: "number", min: 1800, max: 2099, "aria-label": label, value: rule[key] || "",
    oninput: (event) => {
      if (event.target.value) rule[key] = Math.trunc(Number(event.target.value));
      else delete rule[key];
      changed();
    },
  });
  return el("div", { className: "row" }, el("label", {}, "Years"),
    el("div", { className: "years" }, input("from_year", "From year"), "to", input("to_year", "To year")));
}

const isEmpty = (rule) => Object.keys(rule).length === 0;

// ruleList edits a station's include or exclude rules in place.
function ruleList(station, key, { heading, hint, none, button }, folder, changed) {
  const cards = el("div");
  const counts = new Map(); // rule → element saying how many tracks it matches
  const draw = () => {
    counts.clear();
    const rules = station[key] ?? [];
    cards.replaceChildren(...rules.map((rule, i) => {
      const count = el("span", { className: "small muted" });
      counts.set(rule, count);
      return el("div", { className: "rule", role: "group", "aria-label": `${heading}, rule ${i + 1}` },
        el("div", { className: "rule-head" }, count, el("button", {
          type: "button", className: "plain", "aria-label": `Remove rule ${i + 1}`,
          onclick: () => {
            station[key] = rules.filter((r) => r !== rule);
            if (!station[key].length) delete station[key];
            draw();
            changed();
            add.focus();
          },
        }, "Remove rule")),
        ...Object.keys(fieldNames).map((field) => chips(rule, field, folder, changed)),
        years(rule, changed));
    }));
    if (!rules.length) cards.append(el("p", { className: "muted" }, none));
  };
  const add = el("button", {
    type: "button",
    onclick: () => {
      station[key] = [...(station[key] ?? []), {}];
      draw();
      changed();
      cards.lastElementChild.querySelector("input").focus();
    },
  }, button);
  draw();
  return {
    node: el("section", { className: "rules" }, el("h2", {}, heading), el("p", { className: "small muted" }, hint), cards, add),
    // numbers are the matches of each rule, or null while they are unknown.
    showCounts(numbers) {
      (station[key] ?? []).forEach((rule, i) => {
        const text = isEmpty(rule) ? "Empty rule: fill in at least one field" : !numbers ? "" : numbers[i] ? `Matches ${plural(numbers[i], "track")}` : "Matches nothing. Check the spelling";
        counts.get(rule).textContent = text;
      });
    },
  };
}

// ---- Station builder ----

function slug(name) {
  return name.normalize("NFD").replace(/[\u0300-\u036f]/g, "").toLowerCase()
    .replace(/&/g, " and ").replace(/['’]/g, "").replace(/[^a-z0-9]+/g, "-").replace(/^-+/, "").slice(0, 63).replace(/-+$/, "");
}

async function stationPage(signal, id) {
  let saved = { name: "", id: "", include: [{}] };
  let was = "";
  if (id) {
    const { stations, error } = await request("GET", "api/stations", null, signal);
    const found = stations.find((s) => s.station.id === id);
    if (!found) {
      page.replaceChildren(error ? brokenFile(error) : warning(el("p", {}, "There is no such station. ", el("a", { href: "#/" }, "See all stations"))));
      return;
    }
    saved = found.station;
    was = found.version;
  }
  const station = structuredClone(saved);
  const original = JSON.stringify(station);
  let done = false;
  unsaved = () => !done && JSON.stringify(station) !== original;

  const problem = el("div");
  const save = el("button", { type: "submit", className: "primary" }, id ? "Save changes" : "Create station");
  const folder = () => station.tracks_dir || ".";

  // Without rules the station plays its folder, so the file has to name one.
  const toSend = () => ({ ...station, tracks_dir: station.tracks_dir || (station.include?.length ? "" : ".") });

  const previewBox = previewPanel(signal, toSend, (found) => {
    include.showCounts(found?.include);
    exclude.showCounts(found?.exclude);
  });
  const changed = () => {
    const rules = [...(station.include ?? []), ...(station.exclude ?? [])];
    const incomplete = rules.some(isEmpty);
    save.disabled = !station.name.trim() || !station.id || incomplete || (id && !unsaved());
    include.showCounts(null);
    exclude.showCounts(null);
    previewBox.update(incomplete);
  };

  const idInput = el("input", {
    id: "station-id", value: station.id, disabled: Boolean(id), required: true, pattern: "[a-z0-9][a-z0-9\\-]{0,62}", autocapitalize: "none",
    title: "Lowercase letters, digits and hyphens",
    oninput: () => { station.id = idInput.value; ownID = true; changed(); },
  });
  let ownID = false;
  const nameInput = el("input", {
    id: "station-name", value: station.name, required: true, autocomplete: "off",
    oninput: () => {
      station.name = nameInput.value;
      if (!id && !ownID) idInput.value = station.id = slug(station.name);
      changed();
    },
  });

  const setFolder = (name) => {
    folderInput.value = name;
    if (name.trim() && name.trim() !== ".") station.tracks_dir = name.trim().replace(/\/+$/, "");
    else if (saved.tracks_dir === ".") station.tracks_dir = ".";
    else delete station.tracks_dir;
    changed();
  };
  const folderInput = el("input", {
    id: "station-folder", value: folder() === "." ? "" : folder(), placeholder: "The whole library",
    oninput: () => setFolder(folderInput.value),
  });
  const folderList = suggestions(folderInput, "path", () => ".", setFolder);

  const include = ruleList(station, "include", {
    heading: "What to play",
    hint: "A track plays if it fits at least one rule. To fit a rule, it has to match every field you fill in, and any one of the names in a field.",
    none: "No rules, so the station plays everything in its folder.",
    button: "Add another rule",
  }, folder, changed);
  const exclude = ruleList(station, "exclude", {
    heading: "What to leave out",
    hint: "A track that fits any of these rules never plays.",
    none: "Nothing is left out.",
    button: "Add a rule",
  }, folder, changed);

  const fail = (error) => {
    const conflict = error.status === 409;
    problem.replaceChildren(warning(
      el("p", {}, `This wasn't saved: ${error.message}.`.replace(/\.\.$/, ".")),
      conflict && id ? el("p", {}, el("button", {
        type: "button",
        onclick: () => { done = true; open(); },
      }, "Discard my changes and load the current version")) : null));
    problem.scrollIntoView({ block: "nearest" });
  };
  const finish = (text) => {
    done = true;
    location.hash = "#/";
    say(text);
  };

  const form = el("form", {
    onsubmit: async (event) => {
      event.preventDefault();
      save.disabled = true;
      problem.replaceChildren();
      try {
        await request("PUT", `api/stations/${station.id}?was=${was}`, toSend());
        finish(`Saved. ${station.name} changes on air within about 10 seconds.`);
      } catch (error) {
        fail(error);
        save.disabled = false;
      }
    },
    // Enter in a field would otherwise save a half-finished station.
    onkeydown: (event) => { if (event.key === "Enter" && event.target.tagName === "INPUT") event.preventDefault(); },
  },
    el("div", { className: "field" }, el("label", { htmlFor: "station-name" }, "Name"), nameInput),
    el("div", { className: "field" }, el("label", { htmlFor: "station-id" }, "ID"), idInput,
      el("p", { className: "small muted" }, id ? "Part of the station's address, so it can't change." : "Part of the station's address. It can't change later.")),
    el("div", { className: "field" }, el("label", { htmlFor: "station-folder" }, "Folder"),
      el("div", { className: "chips" }, folderInput, folderList),
      el("p", { className: "small muted" }, "Leave this empty to pick from the whole library.")),
    include.node,
    exclude.node,
    el("label", { className: "check" }, el("input", {
      type: "checkbox", checked: !station.disabled,
      onchange: (event) => {
        if (event.target.checked) delete station.disabled;
        else station.disabled = true;
        changed();
      },
    }), "Available to listeners"),
    problem,
    id && !station.disabled ? el("p", { className: "small muted" }, "Saving restarts the station, so anyone listening hears a short gap. Changing the rules also moves it to a different track.") : null,
    el("div", { className: "actions" }, save, el("a", { className: "button", href: "#/" }, "Cancel"),
      id ? el("button", {
        type: "button", className: "delete",
        onclick: async () => {
          if (!confirm(`Delete ${saved.name}? Anyone listening is cut off. You can get it back from the history on the station file page.`)) return;
          try {
            await request("DELETE", `api/stations/${id}?was=${was}`);
            finish(`${saved.name} was deleted.`);
          } catch (error) {
            fail(error);
          }
        },
      }, "Delete station") : null));

  page.replaceChildren(
    el("div", { className: "title" }, el("h1", {}, id ? saved.name : "New station")),
    el("div", { className: "builder" }, form, previewBox.node));
  changed();
  if (!id) nameInput.focus();
}

// previewPanel shows what the station would play.
function previewPanel(signal, station, report) {
  const result = el("div", { className: "result" });
  const node = el("aside", { className: "preview", "aria-label": "Preview" }, el("h2", {}, "Preview"), result);
  let timer;
  let pending = new AbortController();
  signal.addEventListener("abort", () => { clearTimeout(timer); pending.abort(); });

  const load = async () => {
    pending = new AbortController();
    const { signal: current } = pending;
    try {
      const found = await request("POST", "api/preview", station(), current);
      report(found);
      show(found);
    } catch (error) {
      if (error.name === "AbortError") return;
      result.replaceChildren(el("p", {}, error.message));
    }
    node.setAttribute("aria-busy", "false");
  };
  const show = (found) => {
    if (!found.tracks) {
      result.replaceChildren(el("p", { className: "count" }, "No tracks"), el("p", {}, "With these rules the station has nothing to play and stays off air."));
      return;
    }
    const hours = found.hours < 10 ? found.hours.toFixed(1) : number(Math.round(found.hours));
    result.replaceChildren(
      el("p", { className: "count" }, plural(found.tracks, "track")),
      el("p", { className: "muted" }, `${hours} hours of music by ${plural(found.artists, "artist")}`),
      el("h3", {}, "Most tracks"),
      el("ul", { className: "top" }, ...found.top_artists.map((a) => el("li", {}, el("span", {}, a.name), el("span", {}, number(a.tracks))))),
      el("div", { className: "rule-head" }, el("h3", {}, "Random picks"), el("button", { type: "button", className: "plain", onclick: () => update(false, 0) }, "Pick others")),
      el("ul", {}, ...found.sample.map((t) => el("li", {}, t.title, el("br"),
        el("span", { className: "muted" }, [t.artist, t.album, t.year || "", t.genre].filter(Boolean).join(" · "))))));
  };
  const update = (incomplete, delay = PREVIEW_DELAY_MS) => {
    clearTimeout(timer);
    pending.abort();
    node.setAttribute("aria-busy", String(!incomplete));
    if (incomplete) result.replaceChildren(el("p", { className: "muted" }, "Fill in the empty rule to see what the station would play."));
    else timer = setTimeout(load, delay);
  };
  return { node, update };
}

// ---- Station file ----

async function filePage(signal) {
  const file = await request("GET", "api/file", null, signal);
  const text = el("textarea", { id: "file", spellcheck: false, value: file.text, oninput: () => changed() });
  const save = el("button", { type: "button", className: "primary" }, "Save file");
  const problem = el("div");
  let done = false;
  const changed = () => { save.disabled = text.value === file.text; };
  unsaved = () => !done && text.value !== file.text;
  save.addEventListener("click", async () => {
    save.disabled = true;
    problem.replaceChildren();
    try {
      await request("PUT", "api/file", { version: file.version, text: text.value });
      done = true;
      say("Saved. Stations change on air within about 10 seconds.");
      open();
    } catch (error) {
      problem.replaceChildren(warning(el("p", {}, `This wasn't saved: ${error.message}.`),
        error.status === 409 ? el("p", {}, "Copy your changes, then reload the page to see the current file.") : null));
      changed();
    }
  });
  const versions = (file.history ?? []).map((v) => el("li", {},
    el("span", {}, new Date(v.saved).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "medium" }),
      el("br"), el("span", { className: "small muted" }, v.valid ? plural(v.stations, "station") : "Has a mistake")),
    v.current ? el("span", { className: "small" }, "Current") : el("button", {
      type: "button", className: "plain",
      onclick: () => {
        if (unsaved() && !confirm("Replace the text you have changed?")) return;
        text.value = v.text;
        changed();
        text.scrollIntoView({ block: "nearest" });
        say("Loaded. Save the file to put this version on air.");
      },
    }, "Load this version")));
  page.replaceChildren(
    el("div", { className: "title" }, el("h1", {}, "Station file")),
    file.error ? warning(el("p", {}, el("strong", {}, "This file has a mistake in it: "), file.error),
      el("p", {}, "Fix it below, or load an earlier version.")) : "",
    el("div", { className: "builder" },
      el("div", {},
        el("p", {}, el("label", { htmlFor: "file" }, "Every station, in the order listeners see them. A file with a mistake in it can't be saved here.")),
        text, problem, el("p", { className: "actions" }, save)),
      el("section", { className: "preview" }, el("h2", {}, "History"),
        versions.length ? el("ul", { className: "history" }, ...versions) : el("p", { className: "muted" }, "Earlier versions appear here."))));
  changed();
}

// ---- Navigation ----

async function open() {
  leave();
  const controller = new AbortController();
  leave = () => controller.abort();
  unsaved = () => false;
  shownAddress = location.hash;
  const [, kind, id] = location.hash.split("/");
  for (const link of document.querySelectorAll("nav a")) {
    if ((link.getAttribute("href") === "#/file") === (kind === "file")) link.setAttribute("aria-current", "page");
    else link.removeAttribute("aria-current");
  }
  try {
    if (kind === "file") await filePage(controller.signal);
    else if (kind === "new") await stationPage(controller.signal);
    else if (kind === "station") await stationPage(controller.signal, decodeURIComponent(id));
    else await listPage(controller.signal);
  } catch (error) {
    if (error.name !== "AbortError") page.replaceChildren(warning(el("p", {}, error.message), el("p", {}, el("button", { type: "button", onclick: open }, "Try again"))));
  }
}

window.addEventListener("hashchange", () => {
  if (location.hash === shownAddress) return;
  if (unsaved() && !confirm("Leave without saving your changes?")) {
    location.hash = shownAddress;
    return;
  }
  window.scrollTo(0, 0);
  open();
});
window.addEventListener("beforeunload", (event) => { if (unsaved()) event.preventDefault(); });
open();
