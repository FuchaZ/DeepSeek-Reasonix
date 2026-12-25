"use strict";
const net = require("node:net");
const fs = require("node:fs");
const lock = require("../../../internal/platform/computer/cua-driver.lock.json");
const args = process.argv.slice(2);
const socket = args[args.indexOf("--socket") + 1];
const deferred = args.includes("--defer-permissions");
process.umask(deferred ? 0o022 : 0o177);
const server = net.createServer(peer => {
  if ((fs.statSync(socket).mode & 0o777) !== 0o600) process.exit(2);
  peer.on("data", () => peer.end(JSON.stringify({ ok: true, result: { pid: process.pid, embedded: true, host_bundle_id: lock.host_bundle_id, driver_version: lock.version, contract_version: lock.contract_version, tools_list_schema_version: lock.tools_list_schema_version, capability_version: lock.capability_version, mcp_protocol_version: lock.protocol_version } }) + "\n"));
});
server.listen(socket);
process.on("message", message => {
  if (message === "secure") fs.chmodSync(socket, 0o600);
});
process.stdin.resume();
process.stdin.on("end", () => server.close(() => process.exit(0)));
