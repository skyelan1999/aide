'use strict';
// Trusted pure fixture. It has no resource identity, credentials or output path.
// Node itself is NOT sandboxed: this fixture is not a malicious-plugin boundary.
let input = '';
process.stdin.setEncoding('utf8');
process.stdin.on('data', chunk => { input += chunk; if (input.length > 1048576) process.exit(2); });
process.stdin.on('end', () => {
  const value = JSON.parse(input);
  if (typeof value.payload !== 'string' || Object.keys(value).length !== 1) process.exit(2);
  process.stdout.write(JSON.stringify({candidate: value.payload, toolVersion: 'v1'}));
});
