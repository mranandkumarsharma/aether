// The commands an agent may run, as the lines of a text box: name = program
// arguments. An argument that is empty, has a space, or begins with a quote is
// written in double quotes, in which \" is a quote, \\ a backslash and \n a new
// line, so that a command read back is the one that was written.

const quoted = (arg) => (arg === "" || /\s/.test(arg) || arg.startsWith('"')
  ? '"' + arg.replace(/[\\"]/g, "\\$&").replace(/\n/g, "\\n") + '"' : arg);

export const argvText = (argv) => argv.map(quoted).join(" ");
export const commandText = (c) => c.name + " = " + argvText(c.argv);

export function readCommand(line) {
  const at = line.indexOf("=");
  const name = at < 0 ? "" : line.slice(0, at).trim();
  const argv = [];
  let rest = line.slice(at + 1).trim();
  while (name && rest) {
    const one = rest.match(/^(?:"((?:[^"\\]|\\.)*)"|([^\s"]\S*))(?=\s|$)/);
    if (!one) throw new Error("In the command " + name + ", close the quotes, and leave a space after them.");
    argv.push(one[2] ?? one[1].replace(/\\([\\"n])/g, (_, c) => (c === "n" ? "\n" : c)));
    rest = rest.slice(one[0].length).trim();
  }
  if (!argv.length) throw new Error("Write each command as name = program arguments, on its own line, not: " + line);
  return { name, argv };
}
