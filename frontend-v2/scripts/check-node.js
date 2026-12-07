/**
 * Enforce a supported Node.js range for this project.
 * We intentionally pin to LTS to avoid native/optional dependency platform issues (e.g., rollup binaries).
 */
const [majorStr] = process.versions.node.split(".");
const major = Number(majorStr);

if (!Number.isFinite(major) || major < 20 || major >= 23) {
  console.error("\n❌ Unsupported Node.js version: " + process.versions.node);
  console.error("✅ Please use Node.js 20 LTS (recommended) or 22.x if explicitly validated.");
  console.error("   Suggested: install Node 20 and re-run: npm install\n");
  process.exit(1);
}
