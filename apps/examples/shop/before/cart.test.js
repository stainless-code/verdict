import assert from "node:assert";
import test from "node:test";

import { total } from "./cart.js";

test("a cart keeps its total", () => {
  assert.equal(total([{ price: 5, quantity: 2 }]), 10);
});
