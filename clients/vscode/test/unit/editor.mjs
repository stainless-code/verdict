// bun fixes a mocked module's export names at its first mock in a run, so every
// test file standing in for the editor spreads all of them.
export const exported = {
  CodeAction: class {},
  EventEmitter: class {},
  Uri: {},
  ViewColumn: {},
  commands: {},
  window: {},
  workspace: {},
};
