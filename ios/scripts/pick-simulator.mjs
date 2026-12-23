#!/usr/bin/env node
// Prints an xcodebuild destination for the newest available iPhone simulator, e.g.  platform=iOS Simulator,id=<udid>
//   xcrun simctl list devices available --json | node ios/scripts/pick-simulator.mjs
// CI uses it because a hosted runner does not have the same simulators as a developer's Mac.
import { readFileSync } from 'node:fs';

const { devices } = JSON.parse(readFileSync(0, 'utf8'));
const version = (runtime) => (/iOS-([\d-]+)$/.exec(runtime)?.[1] ?? '').split('-').map(Number);
const newer = (a, b) => {
  for (let i = 0; i < Math.max(a.length, b.length); i++) if ((a[i] ?? 0) !== (b[i] ?? 0)) return (b[i] ?? 0) - (a[i] ?? 0);
  return 0;
};

const runtimes = Object.keys(devices).filter((r) => /SimRuntime\.iOS-/.test(r)).sort((a, b) => newer(version(a), version(b)));
for (const runtime of runtimes) {
  // Plain iPhones only: the SE and "e" models have a different screen, and iPads are not a target.
  const phone = devices[runtime].find((d) => d.isAvailable !== false && /^iPhone (\d+|Air)( Pro| Plus| Pro Max)?$/.test(d.name));
  if (phone) {
    console.log(`platform=iOS Simulator,id=${phone.udid}`);
    process.exit(0);
  }
}
console.error('no available iPhone simulator found');
process.exit(1);
