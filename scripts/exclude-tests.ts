const MARKER = "# ghstats: keep tests out of GitHub language statistics";
const BLOCK = [
  MARKER,
  "**/*.test.*      linguist-documentation",
  "**/*.spec.*      linguist-documentation",
  "**/*_test.go     linguist-documentation",
  "**/test/**       linguist-documentation",
  "**/tests/**      linguist-documentation",
  "**/__tests__/**  linguist-documentation",
  "**/e2e/**        linguist-documentation",
].join("\n");

const args = process.argv.slice(2);
const apply = args.includes("--apply");
const owners = args.filter((a) => a !== "--apply");
if (owners.length === 0) {
  console.error("usage: bun scripts/exclude-tests.ts <owner>... [--apply]");
  process.exit(2);
}

const token =
  process.env.GH_TOKEN ??
  Bun.spawnSync(["gh", "auth", "token"]).stdout.toString().trim();
const api = async (path: string, init: RequestInit = {}) =>
  fetch(`https://api.github.com/${path}`, {
    ...init,
    headers: {
      Authorization: `Bearer ${token}`,
      Accept: "application/vnd.github+json",
      ...init.headers,
    },
  });

type Repo = { full_name: string; fork: boolean; archived: boolean; size: number; default_branch: string };

async function listRepos(owner: string): Promise<Repo[]> {
  const user = await (await api(`users/${owner}`)).json();
  const me = await (await api("user")).json();
  const base =
    user.type === "Organization" ? `orgs/${owner}/repos?type=all` : owner === me.login ? "user/repos?affiliation=owner" : `users/${owner}/repos`;
  const out: Repo[] = [];
  for (let page = 1; ; page++) {
    const res = await api(`${base}${base.includes("?") ? "&" : "?"}per_page=100&page=${page}`);
    const batch: Repo[] = await res.json();
    out.push(...batch.filter((r) => r.full_name.split("/")[0].toLowerCase() === owner.toLowerCase()));
    if (batch.length < 100) return out;
  }
}

let failed = 0;
for (const owner of owners) {
  for (const repo of await listRepos(owner)) {
    const name = repo.full_name;
    if (repo.fork || repo.archived || repo.size === 0) {
      console.log(`skip    ${name} (${repo.fork ? "fork" : repo.archived ? "archived" : "empty"})`);
      continue;
    }
    const path = `repos/${name}/contents/.gitattributes`;
    const cur = await api(`${path}?ref=${repo.default_branch}`);
    let content = "";
    let sha: string | undefined;
    if (cur.ok) {
      const body = await cur.json();
      sha = body.sha;
      content = Buffer.from(body.content, "base64").toString("utf8");
    } else if (cur.status !== 404) {
      console.log(`error   ${name}: read ${cur.status}`);
      failed++;
      continue;
    }
    if (content.includes(MARKER)) {
      console.log(`ok      ${name} (already set)`);
      continue;
    }
    const next = (content && !content.endsWith("\n") ? content + "\n" : content) + (content ? "\n" : "") + BLOCK + "\n";
    if (!apply) {
      console.log(`would   ${name} (${sha ? "append" : "create"})`);
      continue;
    }
    const res = await api(path, {
      method: "PUT",
      body: JSON.stringify({
        message: "chore: keep tests out of language statistics",
        content: Buffer.from(next).toString("base64"),
        branch: repo.default_branch,
        ...(sha ? { sha } : {}),
      }),
    });
    if (res.ok) {
      console.log(`done    ${name} (${sha ? "appended" : "created"})`);
    } else {
      console.log(`error   ${name}: write ${res.status} ${(await res.json()).message}`);
      failed++;
    }
  }
}
process.exit(failed ? 1 : 0);
