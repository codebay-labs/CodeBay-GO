import fs from "node:fs";
const root = "designs/codebay-go-design-system";
const recs = fs.readFileSync(root + "/src/asset-records.jsonl", "utf8").trim().split("\n").map(JSON.parse);
// three uploads done before the batch job
recs.unshift(
  { group: "Brand", record: { name: "ink-light.jpg", blob: "0ac0c525d7236ef99327b48b46b9085e", size: 204059, type: "image/jpeg" } },
  { group: "Brand", record: { name: "ink-dark.jpg", blob: "3c73b81a8b52399db56b07b2162bf157", size: 179480, type: "image/jpeg" } },
  { group: "Logos", record: { name: "icon.png", blob: "26431059f78a75ad0e05f8fdbca40ca1", size: 150749, type: "image/png" } },
);
const key = (n) => n.replace(/[^A-Za-z0-9_.\/\-]/g, (c) => "~" + c.charCodeAt(0).toString(16).padStart(2, "0"));
const tiles = { Logos: "l", Brand: "l", "UI Icons": "s", "Agent Marks": "s", "File Icons": "s", Screenshots: "l" };
const groups = ["Logos", "Brand", "UI Icons", "Agent Marks", "File Icons", "Screenshots"];
const assetGroups = {};
for (const g of groups) assetGroups[g] = { name: g, tile: tiles[g], order: [], files: {} };
for (const x of recs) {
  if (x.error) { console.error("ERROR", x.file); process.exitCode = 1; continue; }
  const G = assetGroups[x.group];
  G.files[key(x.record.name)] = x.record;
  G.order.push(x.record.name);
}
assetGroups["Screenshots"].order.sort();
fs.writeFileSync(root + "/src/asset-groups.json", JSON.stringify({ groups, assetGroups }, null, 1));
console.log("groups:", groups.map((g) => g + "=" + assetGroups[g].order.length).join(" "));
