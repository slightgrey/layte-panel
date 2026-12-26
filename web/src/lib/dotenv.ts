/**
 * Reads NAME=value lines as people write them in .env files: empty lines and
 * # comments are skipped, "export " and quotes around a value are removed.
 * Returns the lines it can't read by number.
 */
export function parseDotenv(text: string): { vars: Record<string, string>; problems: number[] } {
  const vars: Record<string, string> = {};
  const problems: number[] = [];
  text.split(/\r?\n/).forEach((raw, i) => {
    const line = raw.trim().replace(/^export\s+/, "");
    if (!line || line.startsWith("#")) return;
    const m = /^([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.*)$/.exec(line);
    if (!m) {
      problems.push(i + 1);
      return;
    }
    let value = m[2]!;
    const quoted = /^(["'`])(.*)\1\s*(?:#.*)?$/.exec(value);
    if (quoted) value = quoted[2]!;
    else value = value.replace(/\s+#.*$/, ""); // a comment after the value
    vars[m[1]!] = value;
  });
  return { vars, problems };
}
