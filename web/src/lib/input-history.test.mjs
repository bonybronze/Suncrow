import { draftFromParts, normalizeMentionDraft, serializeMentionDraft } from "./chat-mentions.ts";
import {
  clearInputHistory,
  INPUT_HISTORY_LIMIT,
  inputHistoryStorageKey,
  loadInputHistory,
  rememberInputHistory,
  subscribeInputHistory,
} from "./input-history.ts";
import assert from "node:assert/strict";
import test from "node:test";

function memoryStorage(seed = {}) {
  const data = new Map(Object.entries(seed));
  return {
    data,
    getItem(key) {
      return data.has(key) ? data.get(key) : null;
    },
    setItem(key, value) {
      data.set(key, String(value));
    },
    removeItem(key) {
      data.delete(key);
    },
  };
}

function textDraft(text) {
  return draftFromParts(text ? [{ type: "text", text }] : []);
}

function texts(entries) {
  return entries.map((entry) => entry.parts.map((part) => part.text ?? "").join(""));
}

test("remember keeps the latest 10 inputs in oldest → newest order", () => {
  const storage = memoryStorage();
  for (let i = 1; i <= 12; i++) rememberInputHistory(storage, "chat:1", textDraft(`msg-${i}`));

  const entries = loadInputHistory(storage, "chat:1");
  assert.equal(entries.length, INPUT_HISTORY_LIMIT);
  assert.deepEqual(texts(entries), [
    "msg-3",
    "msg-4",
    "msg-5",
    "msg-6",
    "msg-7",
    "msg-8",
    "msg-9",
    "msg-10",
    "msg-11",
    "msg-12",
  ]);
  assert.match(storage.getItem(inputHistoryStorageKey("chat:1")), /msg-12/);
  assert.doesNotMatch(storage.getItem(inputHistoryStorageKey("chat:1")), /msg-2"/);
});

test("remember moves a repeated input to the newest position without duplicating it", () => {
  const storage = memoryStorage();
  rememberInputHistory(storage, "chat:1", textDraft("alpha"));
  rememberInputHistory(storage, "chat:1", textDraft("beta"));
  rememberInputHistory(storage, "chat:1", textDraft("alpha"));

  assert.deepEqual(texts(loadInputHistory(storage, "chat:1")), ["beta", "alpha"]);
});

test("blank drafts and whitespace-only drafts are ignored", () => {
  const storage = memoryStorage();
  rememberInputHistory(storage, "chat:1", textDraft("keep"));
  rememberInputHistory(storage, "chat:1", textDraft(""));
  rememberInputHistory(storage, "chat:1", textDraft("   \n\t "));

  assert.deepEqual(texts(loadInputHistory(storage, "chat:1")), ["keep"]);
  assert.deepEqual(rememberInputHistory(storage, "chat:1", textDraft("  ")), loadInputHistory(storage, "chat:1"));
});

test("mentions survive a storage round-trip", () => {
  const storage = memoryStorage();
  const draft = draftFromParts(
    [
      { type: "text", text: "check " },
      { type: "mention", mention_id: "m1" },
      { type: "text", text: " now" },
    ],
    [
      {
        mention_id: "m1",
        source_ref: { entity_kind: "asset", resource_ref_id: 7 },
        selected_hash: "hash-1",
        display: { kind_label_key: "mention.kind.asset", label: "portal.example" },
      },
    ],
  );
  rememberInputHistory(storage, "task:9:main", draft);

  const [restored] = loadInputHistory(storage, "task:9:main");
  assert.equal(serializeMentionDraft(restored), serializeMentionDraft(normalizeMentionDraft(draft)));
  assert.equal(restored.mentions[0].display?.label, "portal.example");
});

test("histories are isolated per scope", () => {
  const storage = memoryStorage();
  rememberInputHistory(storage, "chat:1", textDraft("one"));
  rememberInputHistory(storage, "chat:2", textDraft("two"));
  rememberInputHistory(storage, "task:5:main", textDraft("three"));

  assert.deepEqual(texts(loadInputHistory(storage, "chat:1")), ["one"]);
  assert.deepEqual(texts(loadInputHistory(storage, "chat:2")), ["two"]);
  assert.deepEqual(texts(loadInputHistory(storage, "task:5:main")), ["three"]);
  assert.deepEqual(loadInputHistory(storage, "missing"), []);
});

test("missing, malformed or partially corrupt storage degrades safely", () => {
  const key = inputHistoryStorageKey("chat:1");
  assert.deepEqual(loadInputHistory(null, "chat:1"), []);
  assert.deepEqual(loadInputHistory(memoryStorage(), "chat:1"), []);
  assert.deepEqual(loadInputHistory(memoryStorage({ [key]: "{not-json" }), "chat:1"), []);
  assert.deepEqual(loadInputHistory(memoryStorage({ [key]: JSON.stringify({ entries: ["x"] }) }), "chat:1"), []);

  const corrupt = JSON.stringify([
    null,
    "junk",
    { schema_version: 1, parts: [{ type: "text", text: "   " }], mentions: [] },
    textDraft("valid"),
  ]);
  assert.deepEqual(texts(loadInputHistory(memoryStorage({ [key]: corrupt }), "chat:1")), ["valid"]);
});

test("clear removes the scope entry", () => {
  const storage = memoryStorage();
  rememberInputHistory(storage, "chat:1", textDraft("alpha"));
  clearInputHistory(storage, "chat:1");

  assert.equal(storage.getItem(inputHistoryStorageKey("chat:1")), null);
  assert.deepEqual(loadInputHistory(storage, "chat:1"), []);
});

test("subscribers in the same tab are notified on remember and clear", () => {
  const storage = memoryStorage();
  const seen = [];
  const unsubscribe = subscribeInputHistory("chat:7", (entries) => seen.push(texts(entries)));

  rememberInputHistory(storage, "chat:7", textDraft("one"));
  rememberInputHistory(storage, "chat:7", textDraft("two"));
  rememberInputHistory(storage, "chat:8", textDraft("other scope"));
  clearInputHistory(storage, "chat:7");
  unsubscribe();
  rememberInputHistory(storage, "chat:7", textDraft("after unsubscribe"));

  assert.deepEqual(seen, [["one"], ["one", "two"], []]);
});

test("blocked storage never throws and still updates same-tab listeners", () => {
  const blocked = {
    getItem() {
      throw new Error("blocked");
    },
    setItem() {
      throw new Error("blocked");
    },
    removeItem() {
      throw new Error("blocked");
    },
  };
  const seen = [];
  const unsubscribe = subscribeInputHistory("task:3:worker:11", (entries) => seen.push(texts(entries)));

  assert.deepEqual(loadInputHistory(blocked, "task:3:worker:11"), []);
  const next = rememberInputHistory(blocked, "task:3:worker:11", textDraft("draft survives in memory"));
  clearInputHistory(blocked, "task:3:worker:11");
  unsubscribe();

  assert.deepEqual(texts(next), ["draft survives in memory"]);
  assert.deepEqual(seen, [["draft survives in memory"], []]);
});
