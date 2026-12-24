import test from "node:test";
import assert from "node:assert/strict";
import { diagnosis, failureView, newRouteEvents, newWritebackEvents, routeView, writebackSummary } from "../src/route.js";

const sample = {
  via: "udp", active: 1, setupMs: 160,
  uploadBytes: 2048, downloadBytes: 1048576,
  switches: 0, directFailures: 0, retryAfterMs: 0,
  udp: { rttMs: 43, rtoMs: 100, sentPackets: 140, retransmits: 2, window: 64 },
};

test("UDP separates round-trip and setup timing and identifies uplink retries", () => {
  const view = routeView(sample);
  const rows = Object.fromEntries(view.rows);
  assert.equal(view.value, "43 ms");
  assert.equal(rows["建连用时"], "160 ms");
  assert.equal(rows["上行首发 / 重传"], "140 / 2 包");
  assert.equal(rows["累计上传"], "2.0 KiB");
  assert.equal(rows["累计下载"], "1.0 MiB");
  assert.equal(view.degraded, false);
  assert.equal(routeView({ ...sample, udp: { ...sample.udp, rttMs: 0 } }).value, "--");
});

test("a pending retry warns without marking the live UDP stream disconnected", () => {
  const view = routeView({ ...sample, reason: "udp_retransmits", retryAfterMs: 1001 });
  assert.equal(view.degraded, true);
  assert.equal(view.waiting, false);
  assert.equal(Object.fromEntries(view.rows)["直连冷却剩余"], "2 秒");
});

test("relay, TCP and disconnected routes do not show stale UDP measurements", () => {
  for (const via of ["relay", "tcp"]) {
    const view = routeView({ ...sample, via, setupMs: 0 });
    assert.equal(view.metric, "建连");
    assert.equal(view.value, "<1 ms");
    assert.equal(Object.fromEntries(view.rows)["UDP 往返"], undefined);
  }
  const idle = routeView({ ...sample, active: 0 });
  assert.equal(idle.waiting, true);
  assert.equal(idle.value, "--");
  assert.equal(Object.fromEntries(idle.rows)["当前路径"], undefined);
  assert.equal(routeView(null), null);
});

const history = [
  { at: "2026-12-13T06:11:00Z", kind: "selected", via: "udp" },
  { at: "2026-12-13T06:11:05Z", kind: "disconnected", via: "udp", reason: "direct_disconnected" },
  { at: "2026-12-13T06:11:06Z", kind: "failed", reason: "workspace_offline" },
  { at: "2026-12-13T06:11:07Z", kind: "switched", from: "udp", via: "relay", reason: "direct_disconnected" },
];

test("rates distinguish zero traffic, missing measurements and an idle endpoint", () => {
  const data = { ...sample, uploadBytesPerSec: 1536, downloadBytesPerSec: 0 };
  assert.equal(routeView(data).upload, "1.5 KiB");
  assert.equal(routeView(data).download, "0 B");
  assert.equal(routeView(sample).upload, "--");
  const disconnected = routeView({ ...data, active: 0 });
  assert.equal(disconnected.upload, "--");
  assert.equal(disconnected.uploaded, "2.0 KiB");
});

test("every transition between polls appears once, newest first", () => {
  const first = routeView({ ...sample, history: history.slice(0, 1) });
  const last = routeView({ ...sample, via: "relay", history });
  const changes = newRouteEvents(first, last);
  assert.deepEqual(changes.map((event) => event.kind), ["switched", "failed", "disconnected"]);
  assert.equal(changes[0].title, "UDP 直连 → 中继");
  assert.deepEqual(newRouteEvents(last, last), []);
  assert.deepEqual(newRouteEvents(null, last), []);
  assert.equal(history[0].kind, "selected");
  const rolled = routeView({ ...sample, history: history.slice(2) });
  assert.equal(newRouteEvents(first, rolled).length, 2);
});

test("diagnosis distinguishes offline, partial failure, recovery, and latency", () => {
  const interrupted = { ...sample, history: history.slice(0, 3) };
  const offline = diagnosis("mounted", true, routeView({ ...interrupted, active: 0 }));
  assert.equal(offline.title, "工作区离线");
  assert.equal(offline.label, "等待重连");
  assert.equal(diagnosis("mounted", true, routeView(interrupted)).label, "1 条连接仍可用");
  assert.equal(diagnosis("mounted", true, routeView({ ...sample, via: "relay", history })).tone, "success");
  const slow = { ...sample, udp: { ...sample.udp, rttMs: 200 } };
  assert.equal(diagnosis("mounted", true, routeView(slow)).tone, "pending");
  assert.equal(diagnosis("mounted", true, routeView({ ...slow, via: "tcp" })).tone, "success");
  assert.equal(diagnosis("unmounted", true, null).tone, "pending");
  assert.equal(diagnosis("mounted", false, routeView(sample)).tone, "error");
});

test("writeback activity records pending, failure, conflict, and a completed upload", () => {
  const pending = [{ path: "/src/main.go", state: "pending", size: 12 }];
  const failed = [{ path: "/src/main.go", state: "failed", size: 12, error: "connection refused" }];
  const first = newWritebackEvents([], pending);
  assert.equal(first[0].title, "文件待上传");
  assert.equal(first[0].kind, "pending");
  const fail = newWritebackEvents(pending, failed);
  assert.equal(fail[0].title, "上传失败");
  assert.ok(fail[0].detail.includes("connection refused"));
  const conflict = newWritebackEvents(pending, [{ path: "/src/main.go", state: "conflict", size: 12 }]);
  assert.equal(conflict[0].title, "上传冲突");
  const uploaded = newWritebackEvents(pending, []);
  assert.equal(uploaded[0].title, "已上传到远端");
  assert.deepEqual(newWritebackEvents(pending, pending), []);
  assert.equal(writebackSummary(pending), "待上传 1");
  assert.equal(writebackSummary(failed), "失败 1");
  assert.equal(writebackSummary([]), "");
});

test("drive policy failures name the restricted letter path", () => {
  const view = failureView({ stage: "local", reason: "drive_policy" });
  assert.equal(view.title, "盘符被策略限制");
  assert.equal(diagnosis("unmounted", true, null, { stage: "local", reason: "drive_policy" }).title, "盘符被策略限制");
});

test("failures retain history without treating it as active or echoing unknown codes", () => {
  const error = { stage: "auth", reason: "auth_failed", history };
  assert.equal(failureView(error).events.length, 4);
  assert.equal(diagnosis("unmounted", true, null, error).title, "身份验证失败");
  const unexpected = failureView({ stage: "constructor", reason: "private value" });
  assert.equal(unexpected.code, "unknown");
  assert.ok(!JSON.stringify(unexpected).includes("private value"));
  assert.equal(routeView({ ...sample, via: "toString" }), null);
});
