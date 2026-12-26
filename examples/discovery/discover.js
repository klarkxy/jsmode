const overview = help();
const packages = require.available();
for (const name of ["library", "adjacent"]) {
    if (!overview.includes(name) || !packages.includes(name)) {
        throw new Error("missing package: " + name);
    }
}
const declaration = help("library");
if (!declaration.includes("read")) throw new Error("missing library.read");
declaration
