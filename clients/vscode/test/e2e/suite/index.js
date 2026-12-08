const { writeFileSync } = require("node:fs");
const { join } = require("node:path");
const h = require("./harness.js");

// A step that never settles fails the run instead of holding the editor open.
function within(what, ms, work) {
  let timer;
  return Promise.race([
    work,
    new Promise((_, reject) => {
      timer = setTimeout(() => reject(new Error(`${what} timed out`)), ms);
    }),
  ]).finally(() => clearTimeout(timer));
}

exports.run = async function run() {
  const tests = require(`./${process.env.VV_SCENARIO}.js`);
  const results = [];
  // Written after every test: console output from a closing editor is lost.
  const record = () =>
    writeFileSync(
      join(h.root, "results.json"),
      JSON.stringify({ total: tests.length, results }),
    );
  record();
  const api = await within("activation", 90_000, h.api());
  for (const { name, run: body } of tests) {
    const ui = h.dialogs();
    try {
      await within("test", 180_000, body({ api, ui }));
      results.push({ name });
    } catch (error) {
      results.push({ name, error: String(error.stack ?? error) });
    } finally {
      ui.restore();
      record();
    }
  }
  const failed = results.filter((r) => r.error);
  if (failed.length > 0) throw new Error(`${failed.length} failed`);
};
