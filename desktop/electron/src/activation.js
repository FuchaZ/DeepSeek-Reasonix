"use strict";

// The kernel hands a clicked notification back as one opaque token: base64url
// JSON, because a toast launch argument is spliced into XML and a JSON quote
// would end the attribute. null for anything that does not decode.
function activationTarget(raw) {
  let body;
  try {
    body = JSON.parse(Buffer.from(String(raw ?? ""), "base64url").toString("utf8"));
  } catch {
    return null;
  }
  if (!body || typeof body !== "object") return null;
  const runtime = typeof body.runtime === "string" ? body.runtime : "";
  const session = typeof body.session === "string" ? body.session : "";
  return runtime || session ? { runtime, session } : null;
}

module.exports = { activationTarget };
