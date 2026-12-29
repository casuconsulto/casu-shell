// example extension: ps enricher + `fields` builtin (project object keys).
export const enrichers = {
  ps: ({ text }) => {
    const lines = text.trim().split("\n");
    const head = lines[0].trim().split(/\s+/);
    const objects = lines.slice(1).map((l) => {
      const parts = l.trim().split(/\s+/, head.length);
      const o = {};
      head.forEach((h, i) => { o[h.toLowerCase()] = parts[i] ?? ""; });
      o.command = l.trim().split(/\s+/).slice(head.length - 1).join(" ");
      return o;
    });
    return { objects, kind: "ps-entry" };
  },
};
export const builtins = {
  fields: ({ args, input }) => ({
    objects: (input.objects || []).map((o) =>
      Object.fromEntries(args.map((k) => [k, o[k]]))),
  }),
};
