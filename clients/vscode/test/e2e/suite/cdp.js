// The dashboard is a cross-origin frame no extension API can look into, so the
// test asks the browser itself over its debugging port. The editor's Node has
// no WebSocket, and one request needs very little of the protocol.
const { randomBytes } = require("node:crypto");
const http = require("node:http");

async function targets() {
  const response = await fetch(
    `http://127.0.0.1:${process.env.VV_CDP_PORT}/json/list`,
  );
  return response.json();
}

function frame(text) {
  const payload = Buffer.from(text);
  const mask = randomBytes(4);
  const length =
    payload.length < 126
      ? Buffer.from([0x81, 0x80 | payload.length])
      : Buffer.from([
          0x81,
          0x80 | 126,
          payload.length >> 8,
          payload.length & 0xff,
        ]);
  const masked = Buffer.from(payload.map((byte, i) => byte ^ mask[i % 4]));
  return Buffer.concat([length, mask, masked]);
}

// The first complete server frame's payload and the bytes after it.
function parse(buffer) {
  if (buffer.length < 2) return undefined;
  let length = buffer[1] & 0x7f;
  let start = 2;
  if (length === 126) {
    if (buffer.length < 4) return undefined;
    length = buffer.readUInt16BE(2);
    start = 4;
  } else if (length === 127) {
    if (buffer.length < 10) return undefined;
    length = Number(buffer.readBigUInt64BE(2));
    start = 10;
  }
  if (buffer.length < start + length) return undefined;
  return {
    text: buffer.subarray(start, start + length).toString("utf8"),
    rest: buffer.subarray(start + length),
  };
}

function evaluate(target, expression) {
  return new Promise((resolve, reject) => {
    const url = new URL(target.webSocketDebuggerUrl);
    const request = http.request({
      host: url.hostname,
      port: url.port,
      path: url.pathname,
      headers: {
        Connection: "Upgrade",
        Upgrade: "websocket",
        "Sec-WebSocket-Version": "13",
        "Sec-WebSocket-Key": randomBytes(16).toString("base64"),
      },
    });
    const timer = setTimeout(() => {
      request.destroy();
      reject(new Error("the debugger did not answer"));
    }, 10_000);
    request.on("error", reject);
    request.on("upgrade", (_, socket, head) => {
      let buffer = head;
      const read = (chunk) => {
        buffer = Buffer.concat([buffer, chunk]);
        for (let next = parse(buffer); next; next = parse(buffer)) {
          buffer = next.rest;
          const message = JSON.parse(next.text);
          if (message.id !== 1) continue;
          clearTimeout(timer);
          socket.destroy();
          resolve(message.result?.result?.value);
          return;
        }
      };
      socket.on("data", read);
      socket.write(
        frame(
          JSON.stringify({
            id: 1,
            method: "Runtime.evaluate",
            params: { expression, awaitPromise: true, returnByValue: true },
          }),
        ),
      );
    });
    request.end();
  });
}

module.exports = { targets, evaluate };
