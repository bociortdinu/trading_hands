import { test } from 'node:test';
import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import { resolveGoBinary, spawnGoWithTicket } from './go-runner.mjs';

// --- resolveGoBinary -------------------------------------------------------

test('resolveGoBinary uses GO_BINARY when it runs `go version`', () => {
  const calls = [];
  const spawnSync = (cmd, args) => { calls.push([cmd, args]); return { status: 0 }; };
  const bin = resolveGoBinary({ GO_BINARY: '/snap/bin/go' }, spawnSync);
  assert.equal(bin, '/snap/bin/go');
  assert.deepEqual(calls, [['/snap/bin/go', ['version']]]);
});

test('resolveGoBinary defaults to `go` on PATH when GO_BINARY is unset', () => {
  const spawnSync = () => ({ status: 0 });
  assert.equal(resolveGoBinary({}, spawnSync), 'go');
});

test('resolveGoBinary throws when Go is absent (spawn error)', () => {
  const spawnSync = () => ({ error: new Error('spawn go ENOENT') });
  assert.throws(() => resolveGoBinary({}, spawnSync), /not usable.*ENOENT/s);
});

test('resolveGoBinary throws when `go version` exits non-zero', () => {
  const spawnSync = () => ({ status: 2 });
  assert.throws(() => resolveGoBinary({ GO_BINARY: '/bad/go' }, spawnSync), /not usable.*status 2/s);
});

// --- spawnGoWithTicket -----------------------------------------------------

function fakeChild() {
  const child = new EventEmitter();
  const pipe = new EventEmitter();
  pipe.written = null;
  pipe.end = (data) => { pipe.written = data; };
  child.stdio = [null, null, null, pipe];
  return child;
}

test('spawnGoWithTicket writes the ticket only AFTER spawn, then resolves the exit code', async () => {
  const child = fakeChild();
  const p = spawnGoWithTicket({
    goBinary: 'go', args: ['run', '.'], cwd: '/x', env: {}, ticket: 'TGT-123',
    spawnImpl: () => child,
  });
  // Ticket must NOT be written until the process actually spawns.
  assert.equal(child.stdio[3].written, null);
  child.emit('spawn');
  assert.equal(child.stdio[3].written, 'TGT-123');
  child.emit('exit', 0);
  assert.equal(await p, 0);
});

test('spawnGoWithTicket rejects with a clear error when Go cannot start (ENOENT)', async () => {
  const child = fakeChild();
  const p = spawnGoWithTicket({
    goBinary: 'go', args: [], cwd: '/x', env: {}, ticket: 'T',
    spawnImpl: () => child,
  });
  child.emit('error', new Error('spawn go ENOENT'));
  await assert.rejects(p, /Go process failed to start.*ENOENT/s);
});

test('spawnGoWithTicket rejects (no unhandled crash) when Go dies before reading the ticket', async () => {
  const child = fakeChild();
  const p = spawnGoWithTicket({
    goBinary: 'go', args: [], cwd: '/x', env: {}, ticket: 'T',
    spawnImpl: () => child,
  });
  child.emit('spawn');
  // Go exited early -> the OS raises EPIPE on the fd-3 pipe. Must surface as a rejection.
  child.stdio[3].emit('error', new Error('write EPIPE'));
  await assert.rejects(p, /ticket pipe error.*EPIPE/s);
});

test('spawnGoWithTicket propagates a non-zero exit code', async () => {
  const child = fakeChild();
  const p = spawnGoWithTicket({
    goBinary: 'go', args: [], cwd: '/x', env: {}, ticket: 'T',
    spawnImpl: () => child,
  });
  child.emit('spawn');
  child.emit('exit', 3);
  assert.equal(await p, 3);
});
