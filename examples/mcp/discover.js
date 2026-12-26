// Resolve the bridge functions before asking each server for metadata.
function inspect(module, name) {
  const page = help.search(module + "." + name);
  const match = page.matches.find(item =>
    item.source === "function" && item.module === module && item.name === name);
  if (!match) throw new Error("missing entry: " + module + "." + name);
  console.log(help(match.id));
}

inspect("mcp", "servers");
const catalog = [];
for (const alias of require("mcp").servers()) {
  const module = "mcp/" + alias;
  inspect(module, "tools");
  inspect(module, "call");
  for (const tool of await require(module).tools()) {
    catalog.push({ module, tool });
  }
}

// Both services export lookup. Keep the module name with the operation.
function select(query) {
  const matches = catalog.filter(({ tool }) =>
    tool.name === query || tool.description.includes(query));
  if (matches.length !== 1) throw new Error(query + ": " + matches.length + " matches");
  const { module, tool } = matches[0];
  if (tool.inputSchema?.properties?.sku?.type !== "string") {
    throw new Error("expected a string sku");
  }
  return { module, name: tool.name };
}

const stock = select(inputs.stockQuery);
const price = select(inputs.priceQuery);
({ stock, price });
