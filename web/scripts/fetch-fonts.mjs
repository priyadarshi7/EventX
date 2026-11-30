// General Sans may be used and self-hosted, but its licence (ITF Free Font License) does
// not allow passing the font files on, so they are not in git. This downloads them from
// Fontshare, the official source, before `dev` and `build`. Files already here are kept.
import { existsSync, mkdirSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const folder = join(dirname(fileURLToPath(import.meta.url)), "..", "src", "fonts");
const weights = [400, 500, 600, 700];
const pathFor = (weight) => join(folder, `general-sans-${weight}.woff2`);

async function download(url) {
  const response = await fetch(url, { signal: AbortSignal.timeout(30_000) });
  if (!response.ok) throw new Error(`${url} answered ${response.status}`);
  return response;
}

async function main() {
  if (weights.every((weight) => existsSync(pathFor(weight)))) return;

  const css = await (
    await download(`https://api.fontshare.com/v2/css?f[]=general-sans@${weights.join(",")}`)
  ).text();

  const addresses = new Map();
  for (const [, block] of css.matchAll(/@font-face\s*\{([^}]*)\}/g)) {
    const weight = Number(/font-weight:\s*(\d+)/.exec(block)?.[1]);
    const url = /url\(\s*['"]?([^'")]+\.woff2)/.exec(block)?.[1];
    if (url && !/font-style:\s*italic/.test(block)) {
      addresses.set(weight, new URL(url, "https://api.fontshare.com").href);
    }
  }

  const files = await Promise.all(
    weights.map(async (weight) => {
      const url = addresses.get(weight);
      if (!url) throw new Error(`Fontshare listed no file for weight ${weight}`);
      const bytes = Buffer.from(await (await download(url)).arrayBuffer());
      if (bytes.toString("latin1", 0, 4) !== "wOF2") throw new Error(`${url} is not a WOFF2 file`);
      return [weight, bytes];
    }),
  );

  mkdirSync(folder, { recursive: true });
  for (const [weight, bytes] of files) writeFileSync(pathFor(weight), bytes);
  console.log(`Downloaded General Sans (${weights.join(", ")}) from Fontshare.`);
}

main().catch((error) => {
  console.error(`Could not download the fonts: ${error.message}`);
  process.exit(1);
});
