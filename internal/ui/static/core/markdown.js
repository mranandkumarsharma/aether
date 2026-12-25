// Lays out an answer from a model.

import { el, reveal } from "./dom.js";

// markdown lays out an answer. It builds elements from the text, so nothing in
// the answer can become a tag, a script, or a link.
function inline(text) {
  return text.split(/(`[^`]+`|\*\*[^*]+\*\*|\*[^*\s][^*]*\*)/).map((part) => {
    if (part.length > 2 && part.startsWith("`") && part.endsWith("`")) return el("code", {}, part.slice(1, -1));
    if (part.length > 4 && part.startsWith("**") && part.endsWith("**")) return el("strong", {}, part.slice(2, -2));
    if (part.length > 2 && part.startsWith("*") && part.endsWith("*")) return el("em", {}, part.slice(1, -1));
    return part ? reveal(part) : null;
  }).filter(Boolean).map((p) => (p instanceof Node ? p : document.createTextNode(p)));
}

export function markdown(text) {
  const root = el("div", { class: "md" });
  const rows = String(text).split("\n");
  const isRow = (line) => /^\s*\|.*\|\s*$/.test(line);
  const cells = (line) => line.trim().slice(1, -1).split("|").map((c) => c.trim());
  const marker = /^\s*([-*•]|\d+[.)])\s+/;
  for (let i = 0; i < rows.length; ) {
    const line = rows[i];
    if (!line.trim()) { i++; continue; }
    if (line.trim().startsWith("```")) {
      const code = [];
      for (i++; i < rows.length && !rows[i].trim().startsWith("```"); i++) code.push(rows[i]);
      i++;
      root.append(el("pre", {}, el("code", {}, code.join("\n"))));
    } else if (/^#{1,6}\s/.test(line)) {
      root.append(el("h4", {}, inline(line.replace(/^#+\s+/, ""))));
      i++;
    } else if (isRow(line) && /^[\s|:-]+$/.test(rows[i + 1] || "-x")) {
      const table = el("table", {}, el("tr", {}, cells(line).map((c) => el("th", {}, inline(c)))));
      for (i += 2; i < rows.length && isRow(rows[i]); i++) {
        table.append(el("tr", {}, cells(rows[i]).map((c) => el("td", {}, inline(c)))));
      }
      root.append(table);
    } else if (marker.test(line)) {
      // Items keep their numbers when text stands between them, and blank lines
      // or a line further in belong to the item above.
      const ordered = /^\s*\d/.test(line);
      const items = el(ordered ? "ol" : "ul", {});
      const more = (row) => row !== undefined && (/^\s{2,}\S/.test(row) ? !row.trim().startsWith("```") : marker.test(row) && /^\s*\d/.test(row) === ordered);
      let number = ordered ? parseInt(line, 10) : 0;
      while (i < rows.length) {
        if (!rows[i].trim()) {
          let next = i;
          while (next < rows.length && !rows[next].trim()) next++;
          if (!more(rows[next])) break;
          i = next;
        } else if (marker.test(rows[i])) {
          const nested = /^\s{2,}/.test(rows[i]) && items.childNodes.length > 0;
          if (!nested && /^\s*\d/.test(rows[i]) !== ordered) break;
          items.append(el("li", { class: nested ? "sub" : null, value: ordered && !nested ? number++ : null }, inline(rows[i].replace(marker, ""))));
          i++;
        } else if (more(rows[i])) {
          items.lastChild.append(el("br"), ...inline(rows[i].trim()));
          i++;
        } else break;
      }
      root.append(items);
    } else if (line.startsWith(">")) {
      const quote = [];
      for (; i < rows.length && rows[i].startsWith(">"); i++) quote.push(rows[i].replace(/^>\s?/, ""));
      root.append(el("blockquote", {}, inline(quote.join(" "))));
    } else {
      const paragraph = el("p", {});
      for (let first = true; i < rows.length && rows[i].trim() && !marker.test(rows[i]) && !/^(#{1,6}\s|>|\s*```)/.test(rows[i]) && !isRow(rows[i]); i++, first = false) {
        if (!first) paragraph.append(el("br"));
        paragraph.append(...inline(rows[i]));
      }
      if (!paragraph.childNodes.length) { paragraph.append(...inline(rows[i])); i++; }
      root.append(paragraph);
    }
  }
  return root;
}
