import { readdir, readFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";
import type { Plugin } from "vite";

export interface PackageLocation {
  name: string;
  root: string;
}

export interface LicenseRecord {
  name: string;
  version: string;
  license: string;
  files: { name: string; text: string }[];
}

export function packageFromModulePath(
  modulePath: string,
): PackageLocation | null {
  const cleanPath = modulePath.replace(/[?#].*$/, "").replaceAll("\\", "/");
  const parts = cleanPath.split("/");
  let result: PackageLocation | null = null;
  for (let i = 0; i < parts.length; i += 1) {
    if (parts[i] !== "node_modules" || !parts[i + 1]) continue;
    let end = i + 1;
    if (parts[end]?.startsWith("@")) {
      if (!parts[end + 1]) continue;
      end += 1;
    }
    const nameParts = parts.slice(i + 1, end + 1);
    result = {
      name: nameParts.join("/"),
      root: parts.slice(0, end + 1).join("/"),
    };
    i = end;
  }
  return result;
}

export function formatLicenses(records: LicenseRecord[]): string {
  return [...records]
    .sort(
      (a, b) =>
        a.name.localeCompare(b.name, "en") ||
        a.version.localeCompare(b.version, "en"),
    )
    .map((record) => {
      const files = [...record.files]
        .sort((a, b) => a.name.localeCompare(b.name, "en"))
        .map(({ name, text }) => `--- ${name} ---\n${text.trimEnd()}\n`)
        .join("\n");
      return `${record.name}\nVersion: ${record.version}\nLicense: ${record.license}\n\n${files}`;
    })
    .join("\n\n");
}

const licenseNames = ["LICENSE", "license", "LICENSE.md", "LICENSE.txt"];

async function readPackageRecord(
  location: PackageLocation,
): Promise<LicenseRecord> {
  let metadata: { version?: string; license?: string };
  try {
    metadata = JSON.parse(
      await readFile(path.join(location.root, "package.json"), "utf8"),
    );
  } catch {
    throw new Error(`License metadata missing for package ${location.name}`);
  }
  if (!metadata.version || !metadata.license) {
    throw new Error(
      `Version or license declaration missing for package ${location.name}`,
    );
  }
  const found: LicenseRecord["files"] = [];
  const entries = new Set(await readdir(location.root));
  for (const name of licenseNames) {
    if (!entries.has(name)) continue;
    found.push({
      name,
      text: await readFile(path.join(location.root, name), "utf8"),
    });
  }
  if (entries.has("NOTICE")) {
    found.push({
      name: "NOTICE",
      text: await readFile(path.join(location.root, "NOTICE"), "utf8"),
    });
  }
  if (found.length === 0) {
    throw new Error(`License file missing for package ${location.name}`);
  }
  return {
    name: location.name,
    version: metadata.version,
    license: metadata.license,
    files: found,
  };
}

export function licensesPlugin(): Plugin {
  return {
    name: "entitybase-licenses",
    apply: "build",
    async generateBundle(_options, bundle) {
      const locations = new Map<string, PackageLocation>();
      for (const output of Object.values(bundle)) {
        if (output.type !== "chunk") continue;
        for (const id of Object.keys(output.modules)) {
          const location = packageFromModulePath(id);
          if (location) locations.set(location.root, location);
        }
      }
      const root = path.dirname(fileURLToPath(import.meta.url));
      const localRoot = path.join(root, "src/components/beui");
      locations.set("beUI", { name: "beUI", root: localRoot });
      const tailwindRoot = path.join(root, "node_modules/tailwindcss");
      locations.set(tailwindRoot.replaceAll("\\", "/"), {
        name: "tailwindcss",
        root: tailwindRoot,
      });
      const records: LicenseRecord[] = [];
      for (const location of locations.values()) {
        if (location.name === "beUI") {
          let text: string;
          try {
            text = await readFile(path.join(location.root, "LICENSE"), "utf8");
          } catch {
            throw new Error("License file missing for package beUI");
          }
          records.push({
            name: "beUI",
            version: "local",
            license: "MIT",
            files: [{ name: "LICENSE", text }],
          });
        } else {
          records.push(await readPackageRecord(location));
        }
      }
      this.emitFile({
        type: "asset",
        fileName: "licenses.txt",
        source: formatLicenses(records),
      });
      this.emitFile({ type: "asset", fileName: ".gitkeep", source: "" });
    },
  };
}
