import * as esbuild from "esbuild";
import fs from "node:fs";
import path from "node:path";

const DATASTAR_VERSION = "v1.0.5";
const DATASTAR_URL = `https://cdn.jsdelivr.net/gh/starfederation/datastar@${DATASTAR_VERSION}/bundles/datastar.js`;
const vendorDir = path.resolve("vendor");
const datastarFile = path.join(vendorDir, "datastar.js");
const outDir = path.resolve("../internal/static/dist");

async function ensureDatastar() {
  if (fs.existsSync(datastarFile) && fs.statSync(datastarFile).size > 1000) {
    return;
  }
  fs.mkdirSync(vendorDir, { recursive: true });
  console.log(`Downloading Datastar ${DATASTAR_VERSION} from ${DATASTAR_URL}...`);
  const res = await fetch(DATASTAR_URL);
  if (!res.ok) {
    throw new Error(`Failed to fetch Datastar bundle: HTTP ${res.status}`);
  }
  const text = await res.text();
  fs.writeFileSync(datastarFile, text, "utf8");
}

await ensureDatastar();

fs.rmSync(outDir, { recursive: true, force: true });
fs.mkdirSync(outDir, { recursive: true });

await esbuild.build({
  entryPoints: {
    app: "src/main.js",
    styles: "src/styles.css",
  },
  outdir: outDir,
  bundle: true,
  splitting: true,
  format: "esm",
  minify: true,
  sourcemap: false,
  target: ["es2022"],
  logLevel: "info",
});

console.log(`Bundled Fin frontend assets into ${outDir}`);
