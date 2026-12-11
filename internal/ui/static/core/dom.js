// Building elements. Everything from the daemon may contain text written by a
// model or a tool, so it is only ever inserted as text: no file of this page
// may parse it as HTML.

// Characters that are invisible or reorder text are shown as escapes. Emoji
// joiners are left alone; approval text is already escaped by the daemon.
const deceptive = /(?![‍︀-️])[\p{Cf}\p{Zl}\p{Zp}\p{Default_Ignorable_Code_Point}]|[\u0000-\u0008\u000B-\u001F\u007F-\u009F]/gu;
export const reveal = (value) => String(value).replace(deceptive, (c) => "\\u{" + c.codePointAt(0).toString(16).toUpperCase() + "}");

export function el(tag, attrs, ...children) {
  const node = document.createElement(tag);
  for (const [name, value] of Object.entries(attrs || {})) {
    if (name.startsWith("on")) node.addEventListener(name.slice(2), value);
    else if (value !== false && value != null) node.setAttribute(name, value === true ? "" : value);
  }
  for (const child of children.flat()) {
    if (child != null && child !== false && child !== 0 && child !== "") {
      node.append(child instanceof Node ? child : reveal(child));
    }
  }
  return node;
}

export const button = (label, attrs) => el("button", { type: "button", ...attrs }, label);

export const heading = (title, ...extra) => el("div", { class: "pagehead" }, el("h1", {}, title), el("span", { class: "grow" }), ...extra);
export const empty = (title, text, ...actions) =>
  el("div", { class: "empty" }, el("h2", {}, title), el("p", {}, text), el("div", { class: "actions" }, actions));
export const field = (title, node) => el("div", { class: "field" }, el("label", {}, title), node);
export const lines = (text) => text.split("\n").map((line) => line.trim()).filter(Boolean);

export function filled(node, value) {
  node.value = value;
  return node;
}
export const textBox = (placeholder) => el("input", { type: "text", placeholder });
export const area = (rows, placeholder) => el("textarea", { rows, placeholder });
