import assert from "node:assert/strict";
import test from "node:test";
import { normalizeSearchView, providerLabel, searchReasonLabel } from "./host-search-settings.mjs";

test("the built-in provider is always offered and chosen by default", () => {
  const view = normalizeSearchView({ provider: "gone", providers: [{ name: "finder", display_name: "Finder" }] });
  assert.equal(view.provider, "search");
  assert.deepEqual(view.providers.map((p) => p.name), ["search", "finder"]);
  assert.equal(providerLabel(view.providers[0]), "内置搜索");
  assert.equal(providerLabel(view.providers[1]), "Finder");
  assert.equal(normalizeSearchView(null).available, false);
});

test("a chosen third-party provider is kept and unknown reasons are dropped", () => {
  const view = normalizeSearchView({ provider: "finder", providers: [{ name: "search", built_in: true }, { name: "finder" }], available: true, reason: "weird", common: [".git/", 3] });
  assert.equal(view.provider, "finder");
  assert.equal(view.reason, "");
  assert.deepEqual(view.common, [".git/"]);
});

test("every reason has a label", () => {
  for (const reason of ["off", "program_missing", "provider_unavailable", "not_serving"]) {
    assert.ok(searchReasonLabel(reason).length > 0, reason);
  }
  assert.equal(searchReasonLabel(""), "");
});
