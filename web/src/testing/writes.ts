import { readFileSync, readdirSync, statSync } from "node:fs";
import { dirname, join, relative, resolve } from "node:path";
import { parseSync } from "vite";

// Which controls change something, read from the source (#4252). A handler is
// followed through the functions it calls, the hooks and imports they come from
// and the props a parent hands down, to the request it sends; the request is a
// write by the server's own rule (guestAdmits, internal/api/auth.go).
// read-only-guard.test.ts asks it about every control in the console.

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type Node = any;
type File = { path: string; src: string; program: Node };

const METHODS = ["POST", "PUT", "PATCH", "DELETE"];

// The session's own routes: signing in or out, and ending a View as session.
const SESSION = ["/auth/login", "/auth/logout", "/auth/guest", "/auth/me:stopImpersonation"];

type Spec = { paths: Record<string, Record<string, { "x-omniglass-permission"?: string }>> };

// refusedWrite is guestAdmits, turned round.
export function refusedWrite(spec: Spec, method: string, path: string): boolean {
  if (SESSION.includes(path)) return false;
  if (method !== "POST") return true;
  const tokens = String(spec.paths[path]?.post?.["x-omniglass-permission"] ?? "").split(":");
  return !(tokens.length === 2 && tokens[1] === "read" && !/^\/auth\/me([/:]|$)/.test(path));
}

function sources(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    const p = join(dir, name);
    if (statSync(p).isDirectory()) {
      if (name !== "testing" && name !== "test") sources(p, out);
    } else if (/\.tsx?$/.test(name) && !/\.test\.tsx?$|\.gen\.ts$|\.d\.ts$/.test(name)) out.push(p);
  }
  return out;
}

const isFn = (n: Node) => /^(FunctionDeclaration|FunctionExpression|ArrowFunctionExpression)$/.test(n?.type);
const childrenOf = new WeakMap<Node, Node[]>();
const children = (n: Node): Node[] => {
  let found = childrenOf.get(n);
  if (!found) {
    found = Object.entries(n).flatMap(([k, v]) => (k === "parent" || !v || typeof v !== "object" ? [] : Array.isArray(v) ? v : [v])).filter((c) => c && typeof c.type === "string");
    childrenOf.set(n, found);
  }
  return found;
};
const unwrap = (n: Node): Node => {
  while (n && /^(ParenthesizedExpression|TSAsExpression|TSNonNullExpression|TSSatisfiesExpression|ChainExpression|AwaitExpression|JSXExpressionContainer)$/.test(n.type)) n = n.expression ?? n.argument;
  return n;
};
const nameOf = (k: Node): string | undefined => (k?.type === "Identifier" || k?.type === "JSXIdentifier" ? k.name : k?.type === "Literal" ? String(k.value) : undefined);

export type Handler = { file: string; line: number; tag: string; attr: string; text: string; writes: string[]; element: Node };

export class Console {
  files = new Map<string, File>();
  private reached = new Map<Node, Set<string>>();
  private uses = new Map<Node, Node[]>();

  // extra adds a file that is not on disk, so a test can plant a control.
  constructor(private root: string, private spec: Spec, extra: Record<string, string> = {}) {
    for (const p of sources(root)) this.add(p, readFileSync(p, "utf8"));
    for (const [p, src] of Object.entries(extra)) this.add(join(root, p), src);
    for (const f of this.files.values())
      this.walk(f.program, (n) => {
        if (n.type !== "JSXElement") return;
        for (const c of this.functions(this.resolveTag(n))) this.uses.set(c, [...(this.uses.get(c) ?? []), n]);
      });
  }

  private add(path: string, src: string) {
    const program = parseSync(path, src).program as Node;
    const link = (n: Node) => {
      for (const c of children(n)) {
        c.parent = n;
        link(c);
      }
    };
    link(program);
    program.file = path;
    this.files.set(path, { path, src, program });
  }

  // A see that answers false goes no deeper.
  walk(n: Node, see: (n: Node) => boolean | void) {
    if (see(n) === false) return;
    for (const c of children(n)) this.walk(c, see);
  }

  private fileOf(n: Node): File {
    while (n.parent) n = n.parent;
    return this.files.get(n.file)!;
  }

  // What a name in the scope of `at` was declared as: a function, a value, a
  // parameter or an import.
  private scopes = new Map<Node, Map<string, Node>>();
  private declared(scope: Node): Map<string, Node> {
    const known = this.scopes.get(scope);
    if (known) return known;
    const names = new Map<string, Node>();
    this.scopes.set(scope, names);
    const bind = (pattern: Node, to: Node) => {
      if (pattern?.type === "Identifier") names.set(pattern.name, to);
      else if (pattern?.type === "ObjectPattern")
        for (const p of pattern.properties) if (p.type === "Property" && p.value.type === "Identifier") names.set(p.value.name, { type: "Pick", from: to, key: nameOf(p.key) });
    };
    const statement = (s: Node) => {
      const d = /^Export(Named|Default)Declaration$/.test(s.type) ? s.declaration : s;
      if (d?.type === "FunctionDeclaration" && d.id) names.set(d.id.name, d);
      if (d?.type === "VariableDeclaration") for (const v of d.declarations) if (v.init) bind(v.id, v.init);
      if (s.type === "ImportDeclaration")
        for (const i of s.specifiers) names.set(i.local.name, { type: "Imported", from: s.source.value, name: i.type === "ImportDefaultSpecifier" ? "default" : nameOf(i.imported), at: s });
    };
    if (isFn(scope)) scope.params.forEach((p: Node, i: number) => bind(p, { type: "Param", fn: scope, index: i }));
    else for (const s of scope.body) statement(s);
    return names;
  }

  private lookup(id: Node, name: string): Node {
    for (let n = id.parent; n; n = n.parent) {
      if (!isFn(n) && n.type !== "Program" && n.type !== "BlockStatement") continue;
      const d = this.declared(n).get(name);
      if (d) return d;
    }
    return undefined;
  }

  private exported(from: File, spec: string, name: string, depth = 0): Node {
    if (!spec.startsWith(".") || depth > 5) return undefined;
    const base = resolve(dirname(from.path), spec);
    const file = [base, `${base}.ts`, `${base}.tsx`, `${base}/index.ts`].map((p) => this.files.get(p)).find(Boolean);
    if (!file) return undefined;
    for (const s of file.program.body) {
      if (s.type === "ExportDefaultDeclaration" && name === "default") return s.declaration.type === "Identifier" ? this.declared(file.program).get(s.declaration.name) : s.declaration;
      if (s.type !== "ExportNamedDeclaration" || s.declaration) continue;
      for (const x of s.specifiers) {
        if (nameOf(x.exported) !== name) continue;
        return s.source ? this.exported(file, s.source.value, nameOf(x.local)!, depth + 1) : this.declared(file.program).get(nameOf(x.local)!);
      }
    }
    return this.declared(file.program).get(name);
  }

  // values follows an expression to the functions and objects it can be. An
  // answer reached part way round a loop is not the whole one, so only a fresh
  // question is remembered.
  private found = new Map<Node, Node[]>();
  private values(n: Node, seen?: Set<Node>): Node[] {
    if (seen) return this.follow(n, seen);
    let known = this.found.get(n);
    if (!known) this.found.set(n, (known = this.follow(n, new Set())));
    return known;
  }

  private follow(n: Node, seen: Set<Node>): Node[] {
    n = unwrap(n);
    if (!n || seen.has(n)) return [];
    seen = new Set(seen).add(n);
    const all = (...ns: Node[]) => ns.flatMap((x) => this.values(x, seen));
    if (isFn(n) || n.type === "ObjectExpression") return [n];
    switch (n.type) {
      case "Identifier":
      case "JSXIdentifier": {
        const d = this.lookup(n, n.name);
        return d ? all(d) : [];
      }
      case "Imported": {
        const d = this.exported(this.fileOf(n.at), n.from, n.name);
        return d ? all(d) : [];
      }
      case "Param":
        return n.index === 0 ? [{ type: "Props", fn: n.fn }] : [];
      case "ConditionalExpression":
        return all(n.consequent, n.alternate);
      case "LogicalExpression":
        return all(n.left, n.right);
      case "Pick":
        return this.members(this.values(n.from, seen), n.key, seen);
      case "MemberExpression":
        return n.computed ? [] : this.members(this.values(n.object, seen), nameOf(n.property), seen);
      case "CallExpression":
        return this.functions(n.callee, seen).flatMap((f) => this.returns(f).flatMap((r) => this.values(r, seen)));
      default:
        return [];
    }
  }

  private functions = (n: Node, seen?: Set<Node>) => this.values(n, seen).filter(isFn);

  private returns(fn: Node): Node[] {
    if (fn.body.type !== "BlockStatement") return [fn.body];
    const out: Node[] = [];
    const look = (n: Node) => {
      if (n.type === "ReturnStatement" && n.argument) out.push(n.argument);
      for (const c of children(n)) if (!isFn(c)) look(c);
    };
    look(fn.body);
    return out;
  }

  private members(objects: Node[], key: string | undefined, seen: Set<Node>): Node[] {
    return objects.flatMap((o) => {
      if (o.type === "ObjectExpression") {
        const p = o.properties.find((x: Node) => x.type === "Property" && nameOf(x.key) === key);
        return p ? this.values(p.value, seen) : [];
      }
      // A component's prop is whatever each place that draws it passes.
      if (o.type === "Props")
        return (this.uses.get(o.fn) ?? []).flatMap((use) => {
          const a = use.openingElement.attributes.find((x: Node) => x.type === "JSXAttribute" && nameOf(x.name) === key);
          return a?.value ? this.values(a.value, seen) : [];
        });
      return [];
    });
  }

  private resolveTag(el: Node): Node {
    const name = el.openingElement.name;
    return name.type === "JSXIdentifier" && /^[A-Z]/.test(name.name) ? name : undefined;
  }

  // writes is every refused request a piece of code can send, "POST /x".
  writes(n: Node): Set<string> {
    const known = this.reached.get(n);
    if (known) return known;
    const out = new Set<string>();
    const visited = new Set<Node>();
    const visit = (at: Node) => {
      if (!at || visited.has(at)) return;
      visited.add(at);
      this.walk(at, (x) => {
        // changing(...) sends nothing in a read-only session.
        if (x.type === "CallExpression" && nameOf(x.callee) === "changing") return false;
        // Handing a function on (run: remove, .then(save)) counts as calling it.
        const own = x.type === "Identifier" && x.parent?.type === "MemberExpression" && x.parent.property === x && !x.parent.computed;
        const key = x.type === "Identifier" && x.parent?.type === "Property" && x.parent.key === x && !x.parent.shorthand;
        if (x.type === "CallExpression") this.request(x).forEach((r) => out.add(r));
        if ((x.type === "Identifier" && !own && !key) || x.type === "MemberExpression") this.values(x).filter(isFn).forEach(visit);
      });
    };
    visit(n);
    this.reached.set(n, out);
    return out;
  }

  private request(call: Node): string[] {
    const c = call.callee;
    const text = (a: Node): string | undefined =>
      a?.type === "Literal" ? String(a.value) : a?.type === "TemplateLiteral" ? a.quasis.map((q: Node) => q.value.cooked).join("{}") : undefined;
    let method: string | undefined;
    if (c.type === "MemberExpression" && nameOf(c.object) === "api") method = nameOf(c.property);
    else if (nameOf(c) === "sendRaw" && call.arguments[1]?.type === "ObjectExpression")
      method = text(call.arguments[1].properties.find((p: Node) => nameOf(p.key) === "method")?.value);
    const path = text(unwrap(call.arguments[0]));
    if (!method || !path || !METHODS.includes(method)) return [];
    return refusedWrite(this.spec, method, path) ? [`${method} ${path}`] : [];
  }

  // handlers is every on... attribute (and ref) in the console, with what it can send.
  handlers(): Handler[] {
    const out: Handler[] = [];
    for (const f of this.files.values())
      this.walk(f.program, (n) => {
        if (n.type !== "JSXElement") return;
        for (const a of n.openingElement.attributes) {
          if (a.type !== "JSXAttribute" || !a.value || !/^(on[A-Z]|ref$)/.test(nameOf(a.name) ?? "")) continue;
          out.push({ ...this.at(f, n), attr: nameOf(a.name)!, text: f.src.slice(a.start, a.end), writes: [...this.writes(a.value)], element: n });
        }
      });
    return out;
  }

  // elements is every JSX element with one of these tags.
  elements(tag: RegExp): { file: string; line: number; tag: string; element: Node }[] {
    const out: { file: string; line: number; tag: string; element: Node }[] = [];
    for (const f of this.files.values())
      this.walk(f.program, (n) => {
        if (n.type === "JSXElement" && tag.test(this.tagOf(f, n))) out.push({ ...this.at(f, n), element: n });
      });
    return out;
  }

  // readingActions is every action object marked reads (a menu item, a form's
  // submit, a toast's button), with what running it can send.
  readingActions(): { file: string; line: number; writes: string[] }[] {
    const out: { file: string; line: number; writes: string[] }[] = [];
    for (const f of this.files.values())
      this.walk(f.program, (n) => {
        if (n.type !== "ObjectExpression") return;
        const reads = n.properties.find((p: Node) => p.type === "Property" && nameOf(p.key) === "reads");
        if (!reads || reads.value.type !== "Literal" || reads.value.value !== true) return;
        const writes = new Set<string>();
        for (const p of n.properties) if (/^(on[A-Z]\w*|submit|run)$/.test(nameOf(p.key) ?? "")) this.writes(p.value).forEach((w) => writes.add(w));
        out.push({ file: relative(this.root, f.path), line: f.src.slice(0, n.start).split("\n").length, writes: [...writes] });
      });
    return out;
  }

  // listeners is every addEventListener call, with what its handler can send.
  listeners(): { file: string; line: number; writes: string[] }[] {
    const out: { file: string; line: number; writes: string[] }[] = [];
    for (const f of this.files.values())
      this.walk(f.program, (n) => {
        if (n.type !== "CallExpression" || n.callee.type !== "MemberExpression" || nameOf(n.callee.property) !== "addEventListener" || !n.arguments[1]) return;
        out.push({ file: relative(this.root, f.path), line: f.src.slice(0, n.start).split("\n").length, writes: [...this.writes(n.arguments[1])] });
      });
    return out;
  }

  attr(el: Node, name: string): Node {
    return el.openingElement.attributes.find((a: Node) => a.type === "JSXAttribute" && nameOf(a.name) === name);
  }

  // The module a tag's component comes from ("./ui/Tooltip"), or "" for this file.
  importOf(el: Node): string {
    const tag = this.resolveTag(el);
    const d = tag && this.lookup(tag, tag.name);
    return d?.type === "Imported" ? d.from : "";
  }

  private at(f: File, n: Node) {
    return { file: relative(this.root, f.path), line: f.src.slice(0, n.start).split("\n").length, tag: this.tagOf(f, n) };
  }

  private tagOf(f: File, n: Node): string {
    return f.src.slice(n.openingElement.name.start, n.openingElement.name.end);
  }
}
