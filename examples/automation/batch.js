// Pass a trusted doro executable as one argument, even if its path contains spaces.
const binary = process.argv[2];
if (!binary) throw new Error("pass the path to doro");

const limits = [15, "typo", 30];
const results = await Promise.all(limits.map(async limit => {
  const input = JSON.stringify({ ms: inputs.ms, limit });
  const child = await $`${binary} run --trust-mode=false --inputs ${input} examples/basic/slow.js`
    .quiet().nothrow();
  if (child.exitCode !== 0) return { limit, exit: child.exitCode };
  return { limit, count: child.json().length };
}));
results;
