// The station manager. Pages are drawn from the address after "#", so that the
// browser's back button works: "#/", "#/new", "#/station/<id>",
// "#/ads", "#/new-ad", "#/ad/<id>", "#/listening" and "#/file".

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
    response = await fetch(url, { method, signal, body: body instanceof Blob ? body : body && JSON.stringify(body) });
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

function describe(station, artist) {
  if (station.artist_id) return artist ? `Uploads by ${artist}` : "Uploads by an artist without approved tracks";
  const folder = station.tracks_dir && station.tracks_dir !== "." ? `Folder ${station.tracks_dir}` : "";
  const rules = (station.include ?? []).map(describeRule).join(", or ");
  const without = (station.exclude ?? []).map(describeRule).join(", ");
  return [[folder, rules].filter(Boolean).join(": ") || "The whole library", without && `without ${without}`].filter(Boolean).join(", ");
}

async function listPage(signal) {
  const box = el("div");
  const draw = async () => {
    const { stations, error } = await request("GET", "api/stations", null, signal);
    const rows = stations.map(({ station, artist, on_air: onAir, now_playing: track }) => {
      const state = station.disabled ? "Turned off" : onAir ? "On air" : "Not on air";
      return el("li", {}, el("a", { href: `#/station/${station.id}` },
        el("strong", {}, station.name),
        el("span", { className: "plays small muted" }, describe(station, artist),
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
      }, el("span", {}, v.name), v.tracks ? el("span", { className: "small muted" }, number(v.tracks)) : null)));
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

// chips edits a list of names, such as the genres in a rule. Suggestions are
// for the field named source.
function chips(rule, field, folder, changed, { label = fieldNames[field], source = field } = {}) {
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
  const list = suggestions(input, source, folder, add);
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
  return el("div", { className: "row" }, el("label", { htmlFor: input.id }, label), box);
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
    redraw: draw,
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
  const artists = await request("GET", "api/artists", null, signal);
  const station = structuredClone(saved);
  const original = JSON.stringify(station);
  let done = false;
  unsaved = () => !done && JSON.stringify(station) !== original;

  const problem = el("div");
  const save = el("button", { type: "submit", className: "primary" }, id ? "Save changes" : "Create station");
  const folder = () => station.tracks_dir || ".";

  // Without rules the station plays its folder, so the file has to name one.
  const toSend = () => (station.artist_id ? station : { ...station, tracks_dir: station.tracks_dir || (station.include?.length ? "" : ".") });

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

  // Uploads and the library don't mix, so choosing one puts the other aside.
  let library = {};
  const chooseSource = (artistID) => {
    if (artistID && !station.artist_id) {
      const { tracks_dir, include: plays, exclude: skips } = station;
      library = { tracks_dir, include: plays, exclude: skips };
      for (const key of Object.keys(library)) delete station[key];
    } else if (!artistID && station.artist_id) {
      for (const [key, value] of Object.entries(library)) if (value !== undefined) station[key] = value;
      delete station.artist_id;
      if (!station.include && !station.tracks_dir) station.include = [{}];
      include.redraw();
      exclude.redraw();
    }
    if (artistID) {
      station.artist_id = artistID;
      if (!nameInput.value) {
        nameInput.value = artists.find((a) => a.id === artistID).name;
        nameInput.dispatchEvent(new Event("input"));
      }
    }
    fromLibrary.hidden = Boolean(artistID);
    changed();
  };
  const sources = artists.map((a) => [a.id, `Uploads by ${a.name}${a.label ? ` (${a.label})` : ""}, ${plural(a.tracks, "track")}`]);
  if (saved.artist_id && !artists.some((a) => a.id === saved.artist_id)) sources.push([saved.artist_id, "Uploads by an artist without approved tracks"]);
  const sourceInput = el("select", { id: "station-source", onchange: () => chooseSource(sourceInput.value) },
    ...[["", "The music library"], ...sources].map(([value, text]) => el("option", { value, selected: value === (saved.artist_id ?? "") }, text)));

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

  const fromLibrary = el("div", { hidden: Boolean(station.artist_id) },
    el("div", { className: "field" }, el("label", { htmlFor: "station-folder" }, "Folder"),
      el("div", { className: "chips" }, folderInput, folderList),
      el("p", { className: "small muted" }, "Leave this empty to pick from the whole library.")),
    include.node,
    exclude.node);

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
    sources.length ? el("div", { className: "field" }, el("label", { htmlFor: "station-source" }, "Music from"), sourceInput,
      el("p", { className: "small muted" }, "A station with an artist's uploads plays all of their approved tracks, and nothing else.")) : null,
    fromLibrary,
    el("div", { className: "field ad-tags" },
      chips(station, "ad_tags", () => ".", changed, { label: "Ad tags" }),
      el("p", { className: "small muted" }, "Any words you like, such as Local or Late night. An ad can be set to run on every station with a tag. Listeners don't see them.")),
    el("label", { className: "check" }, el("input", {
      type: "checkbox", checked: !station.disabled,
      onchange: (event) => {
        if (event.target.checked) delete station.disabled;
        else station.disabled = true;
        changed();
      },
    }), "Available to listeners"),
    problem,
    id && !station.disabled ? el("p", { className: "small muted" }, "Saving restarts the station, so anyone listening hears a short gap. Changing the rules also moves it to a different track. Changing only the ad tags does neither.") : null,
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
      result.replaceChildren(el("p", { className: "count" }, "No tracks"), el("p", {}, "The station has nothing to play like this, and stays off air."));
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

// ---- Listening ----

const periods = [[1, "Today"], [7, "Last 7 days"], [30, "Last 30 days"], [90, "Last 90 days"], [365, "Last 365 days"]];
const chosen = { days: 7, station: "" }; // kept when leaving the page and coming back

function duration(hours) {
  const minutes = Math.round(hours * 60);
  if (minutes < 1) return hours > 0 ? "Under 1 min" : "0 min";
  if (minutes < 60) return `${minutes} min`;
  return `${hours.toLocaleString(undefined, { maximumFractionDigits: hours < 10 ? 1 : 0 })} h`;
}

// scale returns the top of an axis: a round number, at or above the maximum,
// with a whole number halfway if the values are whole.
function scale(max, whole) {
  if (whole && max <= 2) return 2;
  const unit = 10 ** Math.floor(Math.log10(max || 1));
  return [1, 2, 4, 6, 8, 10].map((step) => step * unit).find((top) => top >= max && (!whole || top % 2 === 0));
}

function partName(part, hourly) {
  const start = new Date(part.start);
  return hourly
    ? start.toLocaleTimeString(undefined, { hour: "numeric" })
    : start.toLocaleDateString(undefined, { month: "short", day: "numeric" });
}

// columns draws one measure over time. The table below the charts has the same
// numbers for those who can't see or point at them.
function columns(title, { parts, hourly }, value, format, axis, name = (part) => partName(part, hourly)) {
  const top = axis(Math.max(...parts.map(value)));
  const tip = el("div", { className: "tip small", hidden: true });
  const plot = el("div", { className: "plot" },
    ...[1, 0.5, 0].map((share) => {
      const line = el("div", { className: "grid" }, el("span", {}, format(top * share)));
      line.style.bottom = `${share * 100}%`;
      return line;
    }));
  const bars = parts.map((part) => {
    const bar = el("div", { className: "bar" });
    bar.style.height = `${(value(part) / top) * 100}%`;
    const slot = el("div", {
      className: "slot",
      onpointerenter: () => {
        tip.replaceChildren(el("strong", {}, format(value(part))), ` ${name(part)}`);
        tip.hidden = false;
        // Next to the bar, but never past the edge of the chart.
        const middle = slot.offsetLeft + slot.offsetWidth / 2 - tip.offsetWidth / 2;
        tip.style.left = `${Math.max(0, Math.min(middle, plot.clientWidth - tip.offsetWidth))}px`;
      },
      onpointerleave: () => { tip.hidden = true; },
    }, bar);
    return slot;
  });
  plot.append(...bars, tip);
  const every = Math.ceil(parts.length / 6);
  const labels = el("div", { className: "times small muted" }, ...parts.filter((_, i) => i % every === 0).map((part) => {
    const label = el("span", {}, name(part));
    label.style.left = `${((parts.indexOf(part) + 0.5) / parts.length) * 100}%`;
    return label;
  }));
  return el("figure", {}, el("figcaption", {}, title),
    el("div", { className: "chart", role: "img", "aria-label": `${title}. The numbers are in the table below.` }, plot, labels));
}

function table(headings, rows) {
  const cell = (tag, contents, i) => el(tag, headings[i].number ? { className: "number" } : {}, contents);
  return el("div", { className: "scroll" }, el("table", {},
    el("thead", {}, el("tr", {}, ...headings.map((h, i) => cell("th", h.name, i)))),
    el("tbody", {}, ...rows.map((row) => el("tr", {}, ...row.map((contents, i) => cell("td", contents, i)))))));
}

const text = (name) => ({ name });
const amount = (name) => ({ name, number: true });

function nowListening(now, stations) {
  if (!now) return "The number of current listeners isn't available right now.";
  const counts = Object.entries(now).filter(([id]) => !chosen.station || id === chosen.station);
  const total = counts.reduce((sum, [, n]) => sum + n, 0);
  if (!total) return "Nobody is listening right now.";
  const names = new Map(stations.map((s) => [s.id, s.name]));
  return `Listening right now: ${number(total)} (${counts.map(([id, n]) => `${names.get(id) ?? id} ${number(n)}`).join(", ")}).`;
}

function twoLines(first, second) {
  return second ? el("span", {}, first, el("br"), el("span", { className: "small muted" }, second)) : first;
}

const tile = (name, value) => el("div", {}, el("dt", { className: "small muted" }, name), el("dd", {}, value));

function listeningReport(report) {
  const { total, parts, hourly, stations, tracks, artists, plays } = report;
  const now = el("p", {}, nowListening(report.now, stations));
  if (!total.plays) return [now, el("p", { className: "muted" }, "Nobody listened in this period, or it was before the history began.")];
  const time = (started) => new Date(started).toLocaleString(undefined, { weekday: "short", month: "short", day: "numeric", hour: "numeric", minute: "2-digit" });
  return [
    now,
    el("dl", { className: "tiles" },
      tile("Listening time", duration(total.hours)),
      tile("Tune-ins", number(total.tune_ins)),
      tile("Most at the same time", number(total.peak)),
      tile("Tracks played", number(total.plays))),
    el("div", { className: "charts" },
      columns("Listening time", report, (p) => p.hours, duration, hoursAxis),
      columns("Most listeners at the same time", report, (p) => p.peak, number, (max) => scale(max, true))),
    el("details", { id: "numbers" }, el("summary", {}, hourly ? "Numbers by hour" : "Numbers by day"),
      table([text(hourly ? "Hour" : "Day"), amount("Listening time"), amount("Tune-ins"), amount("Most at once"), amount("Tracks")],
        parts.filter((p) => p.plays).map((p) => [partName(p, hourly), duration(p.hours), number(p.tune_ins), number(p.peak), number(p.plays)]))),
    chosen.station ? null : el("section", {}, el("h2", {}, "Stations"),
      table([text("Station"), amount("Listening time"), amount("Tune-ins"), amount("Most at once"), amount("Tracks")],
        stations.map((s) => [s.name, duration(s.hours), number(s.tune_ins), number(s.peak), number(s.plays)]))),
    el("div", { className: "charts" },
      el("section", {}, el("h2", {}, "Most heard tracks"),
        table([text("Track"), amount("Listening time")], tracks.map((t) => [twoLines(t.name, t.by), duration(t.hours)]))),
      el("section", {}, el("h2", {}, "Most heard artists"),
        table([text("Artist"), amount("Listening time")], artists.map((a) => [a.name, duration(a.hours)])))),
    listenersReport(report),
    el("section", {}, el("h2", {}, "What played"),
      el("p", { className: "small muted" }, "Tracks that at least one person heard, latest first.",
        plays.length < total.plays ? ` These are the last ${number(plays.length)} of ${number(total.plays)}.` : ""),
      table([text("Started"), text("Track"), text("Station"), amount("Listeners")],
        plays.map((p) => [time(p.started), twoLines(p.title, [p.artist, p.album].filter(Boolean).join(" · ")), p.station_name, number(p.listeners)]))),
  ].filter(Boolean);
}

const visitNames = ["Under 1 min", "1 to 10 min", "10 to 30 min", "30 to 60 min", "1 to 3 h", "Over 3 h"];
const visitLabels = ["<1", "1–10", "10–30", "30–60", "60–180", ">180"]; // these fit under the bars on a phone
const hoursAxis = (max) => (max > 1 ? scale(max) : scale(max * 60) / 60);

function countryName(code) {
  if (code === "T1") return "Tor network";
  if (code === "XX" || code === "Unknown") return "Unknown";
  return new Intl.DisplayNames(undefined, { type: "region" }).of(code) ?? code;
}

function listenersReport({ about, total }) {
  const several = chosen.days > 1;
  const breakdown = (title, heading, groups, name = (n) => n) => el("section", {}, el("h3", {}, title),
    table([text(heading), amount("Tune-ins"), amount("Listening time")], groups.map((g) => [name(g.name), number(g.tune_ins), duration(g.hours)])));
  return el("section", {}, el("h2", {}, "About the listeners"),
    el("dl", { className: "tiles" },
      tile("Browsers", number(total.browsers)),
      several ? tile("Came back another day", number(about.returned)) : "",
      tile("Typical visit", duration(about.typical_visit))),
    el("div", { className: "charts" },
      columns("Listening time by hour of the day", { parts: about.clock.map((hours, hour) => ({ hours, hour })) }, (p) => p.hours, duration, hoursAxis,
        (p) => new Date(2026, 0, 1, p.hour).toLocaleTimeString(undefined, { hour: "numeric" })),
      columns("Tune-ins by length in minutes", { parts: about.visits.map((count, i) => ({ count, name: visitLabels[i] })) }, (p) => p.count, number, (max) => scale(max, true), (p) => p.name)),
    el("details", { id: "about-numbers" }, el("summary", {}, "Numbers by hour and length"),
      el("div", { className: "charts" },
        table([text("Hour of the day"), amount("Listening time")], about.clock.map((hours, hour) => [new Date(2026, 0, 1, hour).toLocaleTimeString(undefined, { hour: "numeric" }), hours]).filter(([, hours]) => hours).map(([hour, hours]) => [hour, duration(hours)])),
        table([text("Length"), amount("Tune-ins")], about.visits.map((count, i) => [visitNames[i], number(count)])))),
    el("div", { className: "charts" },
      breakdown("Devices", "Device", about.devices),
      breakdown("Apps", "App", about.apps),
      breakdown("Systems", "System", about.systems),
      breakdown("Countries", "Country", about.countries, countryName)));
}

async function listeningPage(signal) {
  const box = el("div", { className: "report" });
  const station = el("select", { id: "station" });
  const days = el("select", { id: "days" }, ...periods.map(([n, name]) => el("option", { value: n }, name)));
  days.value = chosen.days;
  let latest = 0;
  const draw = async () => {
    const turn = ++latest;
    const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
    const report = await request("GET", `api/listening?${new URLSearchParams({ ...chosen, zone })}`, null, signal);
    if (turn !== latest) return; // the choice has changed since
    const options = [["", "All stations"], ...report.stations.map((s) => [s.id, s.name])];
    if (!options.some(([id]) => id === chosen.station)) options.push([chosen.station, chosen.station]);
    // Rebuilding an open menu would close it.
    if (JSON.stringify(options) !== station.dataset.options) {
      station.dataset.options = JSON.stringify(options);
      station.replaceChildren(...options.map(([id, name]) => el("option", { value: id }, name)));
    }
    station.value = chosen.station;
    const opened = [...box.querySelectorAll("details[open]")].map((d) => d.id);
    box.replaceChildren(...listeningReport(report));
    for (const id of opened) box.querySelector(`#${id}`)?.setAttribute("open", "");
    box.removeAttribute("aria-busy");
  };
  const choose = () => {
    chosen.days = Number(days.value);
    chosen.station = station.value;
    box.setAttribute("aria-busy", "true");
    draw().catch((error) => {
      if (error.name === "AbortError") return;
      box.removeAttribute("aria-busy");
      box.replaceChildren(warning(el("p", {}, error.message)));
    });
  };
  days.addEventListener("change", choose);
  station.addEventListener("change", choose);
  await draw();
  page.replaceChildren(
    el("div", { className: "title" }, el("h1", {}, "Listening"),
      el("div", { className: "filters" },
        el("span", {}, el("label", { htmlFor: "days" }, "Period"), days),
        el("span", {}, el("label", { htmlFor: "station" }, "Station"), station))),
    box,
    el("details", { className: "counting small" }, el("summary", {}, "How listeners are counted"),
      el("p", {}, "Each press of play is one tune-in. Players can't be told apart beyond that, so someone who stops and starts again, or changes station, counts again. An interruption of less than a minute doesn't, if the player carries on by itself."),
      el("p", {}, "The web player keeps a random number in the browser, which is how Browsers and Came back are counted. One person with a phone and a computer is two browsers, and clearing the browser's data makes a new one. Apps such as VLC aren't counted there."),
      el("p", {}, "The kind of device, app and system are what the player says about itself. The country comes from Cloudflare, so it is unknown for anyone who doesn't connect through it. Names and addresses aren't recorded.")));
  const timer = setInterval(() => {
    // Not while someone is pointing at a chart or using something in the report.
    if (!box.matches(":hover, :focus-within")) draw().catch(() => {});
  }, REFRESH_MS);
  signal.addEventListener("abort", () => clearInterval(timer));
}

// ---- Ads ----

const stateNames = {
  active: "Running", resting: "Not at this time", upcoming: "Not started yet", paused: "Paused",
  ended: "Its last day is over", finished: "All runs done",
};
const dayNames = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];
const seconds = (ms) => `${number(Math.round(ms / 100) / 10)} s`;
const date = (text) => new Date(`${text}T12:00`).toLocaleDateString(undefined, { dateStyle: "medium" });
const moment = (at) => new Date(at).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });

function describeSchedule(ad) {
  const parts = [];
  if (ad.from_date && ad.to_date) parts.push(`${date(ad.from_date)} to ${date(ad.to_date)}`);
  else if (ad.from_date) parts.push(`From ${date(ad.from_date)}`);
  else if (ad.to_date) parts.push(`Until ${date(ad.to_date)}`);
  if (ad.days?.length) parts.push(ad.days.map((d) => dayNames[d]).join(", "));
  if (ad.from_time) parts.push(`${ad.from_time} to ${ad.to_time}`);
  return parts.join(" · ") || "Any time";
}

// sameTag tells whether two ad tags count as the same, as the worker does.
const tagKey = (name) => {
  const plain = name.trim().toLowerCase();
  return plain.replace(/^the /, "").replace(/[^\p{L}\p{M}\p{Nd}]/gu, "") || plain;
};
const sameTag = (a, b) => tagKey(a) === tagKey(b);

const heardBy = ({ listeners, counting }) => number(listeners) + (counting ? " so far" : "");

const runsOf = ({ ad, runs }) => (ad.max_runs ? `${number(runs)} of ${plural(ad.max_runs, "run")}` : plural(runs, "run"));

async function adsPage(signal) {
  const box = el("div");
  const draw = async () => {
    const [{ ads: list, latest }, { stations }] = await Promise.all([request("GET", "api/ads", null, signal), request("GET", "api/stations", null, signal)]);
    const names = new Map(stations.map((s) => [s.station.id, s.station.name]));
    if (box.contains(document.activeElement)) return;
    box.replaceChildren(...[list.length ? el("ul", { className: "stations" }, ...list.map((listed) => {
      const { ad, state } = listed;
      const where = ad.all_stations ? "All stations" : [
        ...(ad.stations ?? []).map((id) => names.get(id) ?? `${id} (deleted)`),
        ...(ad.tags ?? []).map((name) => `Tagged ${name}`)].join(", ");
      return el("li", {}, el("a", { href: `#/ad/${ad.id}` },
        el("strong", {}, ad.name),
        el("span", { className: "plays small muted" }, `${where} · ${describeSchedule(ad)}`, el("br"),
          `Up to ${ad.times} per ${ad.per} on each station · ${seconds(ad.duration_ms)}`),
        el("span", { className: "small ad-state" }, stateNames[state], el("br"), el("span", { className: "muted" }, runsOf(listed), el("br"), `${number(listed.heard)} heard`))));
    })) : el("p", {}, "There are no ads yet."),
    latest.length ? el("section", { className: "plays-table" }, el("h2", {}, "Latest plays"),
      table([text("Played"), text("Ad"), text("Station"), amount("Listeners")],
        latest.map((run) => [moment(run.at), run.name, names.get(run.station) ?? run.station_name, heardBy(run)]))) : null].filter(Boolean));
  };
  await draw();
  page.replaceChildren(
    el("div", { className: "title" }, el("h1", {}, "Ads"), el("a", { className: "button primary", href: "#/new-ad" }, "New ad")),
    box,
    el("details", { className: "counting small" }, el("summary", {}, "How ads are played and counted"),
      el("p", {}, "Ads play between tracks, never over one. The music waits and then goes on with the next track. Listeners see “Advertisement”, not the ad's name."),
      el("p", {}, "A run is an ad going out once on one station. Stations keep to their schedule when nobody is listening, and so do their ads, so runs that nobody hears count towards the total too."),
      el("p", {}, "Listeners are the tune-ins that heard at least a part of the ad. They show “so far” until about a minute and a half after it ends, when the number is final. The times are when the station played it, and listeners hear it some 20 seconds later."),
      el("p", {}, "At most two ads play in a row, with at least 10 minutes of music before the next. If more are due, the one that has waited longest goes first, so with many ads on a station each runs less often than its rate.")));
  const timer = setInterval(() => draw().catch(() => {}), REFRESH_MS);
  signal.addEventListener("abort", () => clearInterval(timer));
}

async function adPage(signal, id) {
  const [{ ads: list }, { stations }] = await Promise.all([request("GET", "api/ads", null, signal), request("GET", "api/stations", null, signal)]);
  const listed = list.find((l) => l.ad.id === id);
  if (id && !listed) {
    page.replaceChildren(warning(el("p", {}, "There is no such ad. ", el("a", { href: "#/ads" }, "See all ads"))));
    return;
  }
  const ad = structuredClone(listed?.ad ?? {
    name: "", audio: "", duration_ms: 0, stations: [], times: 2, per: "hour", zone: Intl.DateTimeFormat().resolvedOptions().timeZone,
  });
  const original = JSON.stringify(ad);
  let done = false;
  let uploading = false;
  unsaved = () => !done && JSON.stringify(ad) !== original;

  const problem = el("div");
  const save = el("button", { type: "submit", className: "primary" }, id ? "Save changes" : "Create ad");
  const changed = () => {
    save.disabled = uploading || !ad.name.trim() || !ad.audio || !(ad.all_stations || ad.stations?.length || ad.tags?.length) || !ad.times || (id && !unsaved());
  };
  // set changes a field, and leaves it out if it is empty.
  const set = (field, value) => {
    if (value) ad[field] = value;
    else delete ad[field];
    changed();
  };
  const field = (label, input, hint) => {
    input.id ||= `field-${nextID++}`;
    return el("div", { className: "field" }, el("label", { htmlFor: input.id }, label), input, hint ? el("p", { className: "small muted" }, hint) : null);
  };
  const group = (label, ...children) => el("fieldset", {}, el("legend", {}, label), ...children);
  const check = (label, props) => el("label", { className: "check" }, el("input", { type: "checkbox", ...props }), label);

  const name = el("input", { value: ad.name, required: true, autocomplete: "off", oninput: () => { ad.name = name.value; changed(); } });

  // The file is uploaded right away, so that problems show and it can be heard
  // before the ad is saved.
  const sound = el("div", { "aria-live": "polite" });
  const showSound = () => sound.replaceChildren(...(ad.audio ? [
    el("audio", { controls: true, preload: "none", src: `api/ads/audio/${ad.audio}` }),
    el("p", { className: "small muted" }, seconds(ad.duration_ms))] : []));
  const file = el("input", {
    type: "file", accept: "audio/*,.flac,.m4a,.ogg",
    onchange: async () => {
      const [chosenFile] = file.files;
      if (!chosenFile) return;
      uploading = true;
      changed();
      sound.replaceChildren(el("p", { className: "small muted" }, "Uploading and checking the file…"));
      try {
        Object.assign(ad, await request("POST", "api/ads/audio", chosenFile, signal));
        if (!name.value) {
          name.value = ad.name = chosenFile.name.replace(/\.[^.]*$/, "");
        }
        showSound();
      } catch (error) {
        if (error.name === "AbortError") return;
        file.value = "";
        showSound();
        sound.prepend(warning(el("p", {}, `This file wasn't added: ${error.message}.`.replace(/\.\.$/, "."))));
      }
      uploading = false;
      changed();
    },
  });
  showSound();

  const known = stations.map((s) => [s.station.id, s.station.name + (s.station.disabled ? " (turned off)" : "")]);
  for (const gone of ad.stations ?? []) if (!known.some(([key]) => key === gone)) known.push([gone, `${gone} (deleted)`]);
  const some = el("div", { className: "checks", hidden: Boolean(ad.all_stations) }, ...known.map(([key, label]) => check(label, {
    checked: ad.stations?.includes(key) ?? false,
    onchange: (event) => {
      ad.stations = known.map(([k]) => k).filter((k) => (k === key ? event.target.checked : ad.stations?.includes(k)));
      changed();
    },
  })));
  // Says which stations the tags stand for at the moment.
  const tagged = el("p", { className: "small muted", "aria-live": "polite" });
  const showTagged = () => {
    const on = stations.filter((s) => s.station.ad_tags?.some((name) => ad.tags?.some((wanted) => sameTag(name, wanted))));
    tagged.textContent = !ad.tags?.length ? "The ad also runs on every station with at least one of these tags. Stations get their tags on their own page."
      : on.length ? `Stations with these tags now: ${on.map((s) => s.station.name).join(", ")}.` : "No station has any of these tags yet.";
  };
  const byTag = el("div", { className: "ad-tags" });
  const drawTags = () => {
    byTag.replaceChildren(chips(ad, "tags", () => ".", () => { showTagged(); changed(); }, { label: "Ad tags", source: "ad_tags" }), tagged);
    byTag.hidden = Boolean(ad.all_stations);
    showTagged();
  };
  drawTags();
  let picked = ad.stations ?? [];
  let pickedTags = ad.tags;
  const all = check("All stations, also ones added later", {
    checked: Boolean(ad.all_stations),
    onchange: (event) => {
      if (event.target.checked) {
        picked = ad.stations ?? [];
        pickedTags = ad.tags;
        delete ad.stations;
        delete ad.tags;
        ad.all_stations = true;
      } else {
        delete ad.all_stations;
        ad.stations = picked;
        if (pickedTags) ad.tags = pickedTags;
      }
      drawTags();
      some.hidden = event.target.checked;
      changed();
    },
  });

  const picker = (type, key, label) => el("input", { type, value: ad[key] ?? "", "aria-label": label, oninput: (event) => set(key, event.target.value) });
  const days = el("div", { className: "checks days" }, ...dayNames.map((label, day) => check(label, {
    checked: ad.days?.includes(day) ?? true,
    onchange: () => {
      const on = [...days.querySelectorAll("input")].flatMap((box, i) => (box.checked ? [i] : []));
      // No days at all would be the same as every day in the file.
      if (!on.length) [...days.querySelectorAll("input")].forEach((box) => { box.checked = true; });
      set("days", on.length && on.length < 7 ? on : null);
    },
  })));

  const times = el("input", { type: "number", min: 1, value: ad.times, required: true, "aria-label": "Number of runs", oninput: () => { ad.times = Math.trunc(Number(times.value)); changed(); } });
  const per = el("select", { "aria-label": "Per hour or day", onchange: () => { ad.per = per.value; limit(); changed(); } },
    el("option", { value: "hour" }, "per hour"), el("option", { value: "day" }, "per day"));
  per.value = ad.per;
  const limit = () => { times.max = per.value === "hour" ? 6 : 144; };
  limit();
  const total = el("input", { type: "number", min: 1, value: ad.max_runs ?? "", placeholder: "No limit", oninput: () => set("max_runs", Math.trunc(Number(total.value))) });

  const fail = (error) => {
    problem.replaceChildren(warning(
      el("p", {}, `This wasn't saved: ${error.message}.`.replace(/\.\.$/, ".")),
      error.status === 409 ? el("p", {}, el("button", { type: "button", onclick: () => { done = true; open(); } }, "Discard my changes and load the current version")) : null));
    problem.scrollIntoView({ block: "nearest" });
  };
  const finish = (text) => {
    done = true;
    location.hash = "#/ads";
    say(text);
  };
  const form = el("form", {
    onsubmit: async (event) => {
      event.preventDefault();
      save.disabled = true;
      problem.replaceChildren();
      try {
        if (id) await request("PUT", `api/ads/${id}?was=${listed.version}`, ad);
        else await request("POST", "api/ads", ad);
        finish(`Saved. ${ad.name} plays when it is due and a track ends.`);
      } catch (error) {
        fail(error);
        save.disabled = false;
      }
    },
    onkeydown: (event) => { if (event.key === "Enter" && event.target.tagName === "INPUT") event.preventDefault(); },
  },
    field("Name", name, "Only shown on this site. Listeners see “Advertisement”."),
    field("Audio", file, "From 1 second to 2 minutes long."),
    sound,
    group("Stations", all, some, byTag),
    group("When it runs",
      el("div", { className: "pair" }, field("First day", picker("date", "from_date")), field("Last day", picker("date", "to_date"))),
      days,
      el("div", { className: "pair" }, field("From", picker("time", "from_time")), field("To", picker("time", "to_time"))),
      el("p", { className: "small muted" }, `Leave dates empty to start now or run without an end, and times empty for the whole day. An end time before the start is on the next day. Times are in the ${ad.zone.replace(/_/g, " ")} time zone.`)),
    group("How often",
      el("div", { className: "pair" },
        el("div", { className: "field" }, el("label", { htmlFor: times.id = "ad-times" }, "Run rate, on each station"), el("div", { className: "rate" }, times, per)),
        field("Total runs, on all stations together", total)),
      el("p", { className: "small muted" }, "The rate is an upper limit, spread evenly over the hour or the day. The ad stops for good after its total number of runs.")),
    check("Paused", { checked: Boolean(ad.paused), onchange: (event) => set("paused", event.target.checked) }),
    problem,
    el("div", { className: "actions" }, save, el("a", { className: "button", href: "#/ads" }, "Cancel"),
      id ? el("button", {
        type: "button", className: "delete",
        onclick: async () => {
          if (!confirm(`Delete ${listed.ad.name}? This can't be undone. To stop it for now, pause it instead.`)) return;
          try {
            await request("DELETE", `api/ads/${id}?was=${listed.version}`);
            finish(`${listed.ad.name} was deleted.`);
          } catch (error) {
            fail(error);
          }
        },
      }, "Delete ad") : null));

  const names = new Map(known);
  const aside = el("aside", { className: "preview", "aria-label": "Runs" });
  page.replaceChildren(
    el("div", { className: "title" }, el("h1", {}, id ? listed.ad.name : "New ad")),
    el("div", { className: "builder" }, form, aside));
  const showRuns = (listed) => aside.replaceChildren(el("h2", {}, "Runs"),
      ...(listed ? [
        el("p", { className: "count" }, runsOf(listed)),
        el("p", { className: "muted" }, stateNames[listed.state]),
        ...(listed.runs ? [
          el("p", {}, `${number(listed.heard)} of them heard by someone, ${plural(listed.listeners, "listener")} in all`),
          el("h3", {}, "By station"),
          table([text("Station"), amount("Runs"), amount("Heard"), amount("Listeners")],
            listed.by_station.map((on) => [names.get(on.id) ?? on.name, number(on.runs), number(on.heard), number(on.listeners)])),
          el("h3", {}, "Latest"),
          table([text("Played"), amount("Listeners")],
            listed.latest.map((run) => [twoLines(moment(run.at), names.get(run.station) ?? run.station_name), heardBy(run)])),
        ] : [])] : [el("p", { className: "muted" }, "They appear here once the ad has played.")]));
  showRuns(listed);
  if (id) {
    const timer = setInterval(async () => {
      try {
        const now = (await request("GET", "api/ads", null, signal)).ads.find((l) => l.ad.id === id);
        if (now) showRuns(now);
      } catch { /* the next try may work */ }
    }, REFRESH_MS);
    signal.addEventListener("abort", () => clearInterval(timer));
  }
  changed();
  if (!id) name.focus();
}

// ---- Navigation ----

async function open() {
  leave();
  const controller = new AbortController();
  leave = () => controller.abort();
  unsaved = () => false;
  shownAddress = location.hash;
  const [, kind, id] = location.hash.split("/");
  for (const link of document.querySelectorAll('nav a[href^="#"]')) {
    const [, section] = link.getAttribute("href").split("/");
    if (section === ({ ads: "ads", "new-ad": "ads", ad: "ads", listening: "listening", file: "file" }[kind] ?? "")) link.setAttribute("aria-current", "page");
    else link.removeAttribute("aria-current");
  }
  try {
    if (kind === "listening") await listeningPage(controller.signal);
    else if (kind === "file") await filePage(controller.signal);
    else if (kind === "ads") await adsPage(controller.signal);
    else if (kind === "new-ad") await adPage(controller.signal);
    else if (kind === "ad") await adPage(controller.signal, id);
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

// The menu says how many takedown requests wait for a decision.
async function countTakedowns() {
  try {
    const waiting = await request("GET", "/artists/takedowns/new");
    document.getElementById("takedowns").textContent = waiting ? `Takedowns (${waiting} new)` : "Takedowns";
  } catch {
    // catalog-services isn't running. Everything else here works without it.
  }
}
countTakedowns();
setInterval(countTakedowns, REFRESH_MS);
open();
