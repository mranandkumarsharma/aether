// Small line icons, drawn as SVG elements (never parsed from text).

const SVG = "http://www.w3.org/2000/svg";

const PATHS = {
  agent: "M12 3v3M8 7h8a3 3 0 0 1 3 3v6a3 3 0 0 1-3 3H8a3 3 0 0 1-3-3v-6a3 3 0 0 1 3-3ZM9.5 12h.01M14.5 12h.01M9.5 16h5",
  tool: "M14.7 6.3a4 4 0 0 0-5.4 5.4L3 18l3 3 6.3-6.3a4 4 0 0 0 5.4-5.4l-2.5 2.5-2.4-.6-.6-2.4 2.5-2.5Z",
  workflow: "M4 4h6v6H4zM14 14h6v6h-6zM7 10v4a3 3 0 0 0 3 3h4",
  set_variable: "M8 4C6 4 5 5 5 7v2c0 1-1 2-2 3 1 1 2 2 2 3v2c0 2 1 3 3 3M16 4c2 0 3 1 3 3v2c0 1 1 2 2 3-1 1-2 2-2 3v2c0 2-1 3-3 3",
  if_else: "M6 3v12M6 15a3 3 0 1 0 0 6 3 3 0 0 0 0-6ZM18 9a3 3 0 1 0 0-6 3 3 0 0 0 0 6ZM18 9a9 9 0 0 1-9 9",
  switch: "M4 12h5M9 12l4-7h7M9 12l4 7h7M13 12h7",
  for_each: "M17 2l4 4-4 4M3 11V9a3 3 0 0 1 3-3h15M7 22l-4-4 4-4M21 13v2a3 3 0 0 1-3 3H3",
  while: "M21 12a9 9 0 1 1-3-6.7L21 8M21 3v5h-5",
  fail: "M12 8v5M12 16h.01M8 2h8l6 6v8l-6 6H8l-6-6V8l6-6Z",
  stop: "M6 6h12v12H6z",
  webhook: "M18 16.98h-5.99c-1.1 0-1.95.94-2.48 1.9A4 4 0 0 1 2 17c.01-.7.2-1.4.57-2M6 17l3.13-5.78c.53-.97.1-2.18-.5-3.1a4 4 0 1 1 6.89-4.06M12 6l3.13 5.73C15.66 12.7 16.9 13 18 13a4 4 0 0 1 0 8",
  folder: "M4 20h16a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.7-.9l-.8-1.2A2 2 0 0 0 7.9 3H4a2 2 0 0 0-2 2v13c0 1.1.9 2 2 2Z",
  parallel: "M4 4v16M12 4v16M20 4v16M4 12h16",
  break: "M5 12h10M11 8l4 4-4 4M19 5v14",
  continue: "M4 12h12M12 8l4 4-4 4M4 6h8M4 18h8",
  pick: "M9 4H6a2 2 0 0 0-2 2v4l-2 2 2 2v4a2 2 0 0 0 2 2h3M15 4h3a2 2 0 0 1 2 2v4l2 2-2 2v4a2 2 0 0 1-2 2h-3M10 12h4",
  split: "M4 12h6M10 12l6-6h4M10 12l6 6h4",
  join: "M4 6h4l6 6h6M4 18h4l6-6",
  append: "M4 6h12M4 12h12M4 18h7M17 15v6M14 18h6",
  wait_file: "M6 3h9l4 4v14H6zM12 11v4l2 1.5",
  classify: "M4 5h7M4 12h7M4 19h7M15 4l5 5-5 5M20 9h-6",
  extract: "M4 4h10l6 6v10H4zM14 4v6h6M8 14h8M8 17h5",
  ask: "M21 12a8 8 0 0 1-11.6 7.1L3 21l1.9-6.4A8 8 0 1 1 21 12ZM9.5 10a2.5 2.5 0 1 1 3.5 2.3c-.6.3-1 .8-1 1.5M12 16.5h.01",
  approval: "M9 12l2 2 4-4M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18Z",
  sleep_for: "M12 7v5l3 3M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18Z",
  sleep_until: "M4 6h16v14H4zM4 10h16M9 3v4M15 3v4",
  http_request: "M22 2 11 13M22 2l-7 20-4-9-9-4 20-7Z",
  reminders_add: "M9 6h11M9 12h11M9 18h11M4 6l1 1 2-2M4 12l1 1 2-2M4 18h.01",
  reminders_list: "M9 6h11M9 12h11M9 18h11M4.5 6h.01M4.5 12h.01M4.5 18h.01",
  calendar_add: "M5 5h14a1 1 0 0 1 1 1v13a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V6a1 1 0 0 1 1-1ZM8 3v4M16 3v4M4 10h16M12 13v5M9.5 15.5h5",
  calendar_list: "M5 5h14a1 1 0 0 1 1 1v13a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V6a1 1 0 0 1 1-1ZM8 3v4M16 3v4M4 10h16M8 14h8M8 17h5",
  notes_add: "M6 3h9l4 4v14H6zM9 9h6M9 13h6M9 17h4",
  mail_draft: "M4 6h16v12H4zM4 7l8 6 8-6",
  clipboard_copy: "M9 4h6v3H9zM7 5H5v16h14V5h-2M9 12h6M9 16h4",
  open_link: "M14 4h6v6M20 4l-9 9M18 14v5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V7a1 1 0 0 1 1-1h5",
  speak: "M4 9v6h4l5 4V5L8 9zM16 9a4 4 0 0 1 0 6M18.5 6.5a7.5 7.5 0 0 1 0 11",
  run_python: "M8 8l-4 4 4 4M16 8l4 4-4 4M13.5 5l-3 14",
  web_fetch: "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18ZM3 12h18M12 3c2.5 2.5 3.5 5.5 3.5 9s-1 6.5-3.5 9c-2.5-2.5-3.5-5.5-3.5-9s1-6.5 3.5-9Z",
  notify: "M6 8a6 6 0 1 1 12 0c0 7 3 8 3 8H3s3-1 3-8M10 21h4",
  start: "M7 4v16l13-8L7 4Z",
  end: "M4 21V4h12l-2 4 2 4H4",
  plus: "M12 5v14M5 12h14",
  minus: "M5 12h14",
  home: "M3.5 10.5 12 4l8.5 6.5V19a1.5 1.5 0 0 1-1.5 1.5h-4.5V14h-5v6.5H5A1.5 1.5 0 0 1 3.5 19z",
  plug: "M9 7V2.5M15 7V2.5M6 7h12v5a6 6 0 0 1-12 0zM12 18v3.5",
  check: "M5 12.5l4.5 4.5L19 7.5",
  key: "M15.5 7.5a3.5 3.5 0 1 1-3.2 4.9L4 20.7V17h2.5v-2.5H9l1.6-1.6",
  fit: "M8 3H5a2 2 0 0 0-2 2v3M21 8V5a2 2 0 0 0-2-2h-3M3 16v3a2 2 0 0 0 2 2h3M16 21h3a2 2 0 0 0 2-2v-3",
  runs: "M6.5 4.8v14.4L18.5 12z",
  person: "M12 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8ZM4 21a8 8 0 0 1 16 0",
  clock: "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18ZM12 7v5l3 2",
  undo: "M9 14 4 9l5-5M4 9h10a6 6 0 0 1 0 12h-3",
  redo: "M15 14l5-5-5-5M20 9H10a6 6 0 0 0 0 12h3",
  trash: "M4 7h16M10 11v6M14 11v6M5 7l1 13h12l1-13M9 7V4h6v3",
  archive: "M3 4h18v4H3zM5 8v12h14V8M10 12h4",
  copy: "M9 9h11v11H9zM5 15H4V4h11v1",
  up: "M12 19V5M5 12l7-7 7 7",
  sliders: "M4 6h9M17 6h3M4 12h3M11 12h9M4 18h11M19 18h1M15 4v4M9 10v4M17 16v4",
  down: "M12 5v14M19 12l-7 7-7-7",
  back: "M15 18l-6-6 6-6",
  search: "M11 19a8 8 0 1 0 0-16 8 8 0 0 0 0 16ZM21 21l-4.3-4.3",
  alert: "M12 9v4M12 17h.01M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0Z",
  retry: "M3 12a9 9 0 0 1 15-6.7L21 8M21 3v5h-5M21 12a9 9 0 0 1-15 6.7L3 16M3 21v-5h5",
};

export function icon(name, size = 16) {
  const svg = document.createElementNS(SVG, "svg");
  for (const [k, v] of Object.entries({ width: size, height: size, viewBox: "0 0 24 24", fill: "none", stroke: "currentColor",
    "stroke-width": 1.9, "stroke-linecap": "round", "stroke-linejoin": "round", "aria-hidden": "true" })) svg.setAttribute(k, v);
  const path = document.createElementNS(SVG, "path");
  path.setAttribute("d", PATHS[name] || PATHS.tool);
  svg.append(path);
  return svg;
}
