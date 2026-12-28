'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const { target } = require('./platform');
const { expectedArchives, verifyArtifactFiles } = require('./release-contract-test');

const root = path.join(__dirname, '..');
const pkg = require(path.join(root, 'package.json'));

for (const file of ['scripts/install.js', 'scripts/platform.js', 'skills/assh/SKILL.md', 'skills/assh/references/*.md']) {
  assert.ok(pkg.files.includes(file), `package must include ${file}`);
}
assert.ok(pkg.files.includes('AGENT_INSTRUCTIONS.md'), 'package files must include AGENT_INSTRUCTIONS.md');
assert.ok(pkg.files.includes('SYSTEM_PROMPT_snippet.md'), 'package files must include SYSTEM_PROMPT_snippet.md');

assert.deepEqual(target('linux', 'x64'), {
  os: 'linux',
  arch: 'amd64',
  ext: '',
  archiveExt: '.tar.gz',
});
assert.deepEqual(target('darwin', 'arm64'), {
  os: 'darwin',
  arch: 'arm64',
  ext: '',
  archiveExt: '.tar.gz',
});
assert.deepEqual(target('win32', 'x64'), {
  os: 'windows',
  arch: 'amd64',
  ext: '.exe',
  archiveExt: '.zip',
});
assert.throws(() => target('win32', 'arm64'), /windows\/arm64/);
assert.throws(() => target('freebsd', 'x64'), /Unsupported platform/);
assert.throws(() => target('linux', 'ia32'), /Unsupported architecture/);

assert.deepEqual(expectedArchives('1.0.0'), [
  'assh_1.0.0_linux_amd64.tar.gz',
  'assh_1.0.0_linux_arm64.tar.gz',
  'assh_1.0.0_darwin_amd64.tar.gz',
  'assh_1.0.0_darwin_arm64.tar.gz',
  'assh_1.0.0_windows_amd64.zip',
]);
verifyArtifactFiles([
  'assh_1.0.0_linux_amd64.tar.gz',
  'assh_1.0.0_linux_arm64.tar.gz',
  'assh_1.0.0_darwin_amd64.tar.gz',
  'assh_1.0.0_darwin_arm64.tar.gz',
  'assh_1.0.0_windows_amd64.zip',
  'checksums.txt',
], '1.0.0');
assert.throws(() => verifyArtifactFiles([
  'assh_0.0.0_linux_amd64.tar.gz',
  'checksums.txt',
], '1.0.0'), /missing snapshot archive/);

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'assh smoke '));
const installed = path.join(temp, 'node_modules', pkg.name);
const launcher = path.join(installed, pkg.bin.assh);
const options = { cwd: installed, encoding: 'utf8' };

try {
  for (const file of ['package.json', pkg.bin.assh, 'scripts/install.js', 'scripts/platform.js']) {
    const dest = path.join(installed, file);
    fs.mkdirSync(path.dirname(dest), { recursive: true });
    fs.copyFileSync(path.join(root, file), dest);
  }

  const missing = spawnSync(process.execPath, [launcher], options);
  assert.equal(missing.status, 1);
  assert.match(missing.stderr, /assh binary not found/);

  const install = spawnSync(process.execPath, ['scripts/install.js'], {
    ...options,
    env: { ...process.env, AGENT_ASSH_SKIP_DOWNLOAD: '1', npm_config_user_agent: 'npm/11' },
  });
  assert.equal(install.status, 0, install.stderr);

  const windows = process.platform === 'win32';
  if (!windows) {
    assert.equal(fs.readlinkSync(launcher), '../native/assh');
    const fallback = path.join(path.dirname(launcher), 'fallback.js');
    fs.copyFileSync(path.join(root, pkg.bin.assh), fallback);
    const js = spawnSync(process.execPath, [fallback, 'arg one'], options);
    assert.equal(js.status, 0, js.stderr);
    assert.equal(js.stdout.trim(), 'assh smoke arg one');
  }
  const result = windows
    ? spawnSync(process.execPath, [launcher, 'arg one'], options)
    : spawnSync(launcher, ['arg one'], options);
  assert.equal(result.status, 0, result.stderr || result.stdout);
  assert.equal(result.stdout.trim(), 'assh smoke arg one');

  console.log('smoke ok');
} finally {
  fs.rmSync(temp, { recursive: true, force: true });
}
