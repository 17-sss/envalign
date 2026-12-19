#!/usr/bin/env node

import {spawnSync} from 'node:child_process';
import {mkdtempSync, rmSync, statSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {fileURLToPath} from 'node:url';

const repositoryRoot = fileURLToPath(new URL('..', import.meta.url));
const sanitizedEnv = {...process.env};

delete sanitizedEnv.npm_config_verify_deps_before_run;
delete sanitizedEnv.npm_config__jsr_registry;

const expectedFiles = [
  'LICENSE',
  'README.md',
  'bin/envalign.js',
  'package.json',
  'scripts/install.mjs',
  'scripts/npm-runtime.mjs',
];

const binMode = statSync(join(repositoryRoot, 'bin/envalign.js')).mode;
if (process.platform !== 'win32' && (binMode & 0o111) === 0) {
  console.error('bin/envalign.js must be executable');
  process.exit(1);
}

const ownCacheDir = process.env.NPM_CONFIG_CACHE
  ? null
  : mkdtempSync(join(tmpdir(), 'envalign-npm-cache-'));
const cacheDir = process.env.NPM_CONFIG_CACHE ?? ownCacheDir;

try {
  const result = spawnSync('npm', ['pack', '--dry-run', '--json'], {
    cwd: repositoryRoot,
    encoding: 'utf8',
    env: {
      ...sanitizedEnv,
      npm_config_cache: cacheDir,
    },
  });

  if (result.status !== 0) {
    process.stderr.write(result.stderr || '');
    process.stdout.write(result.stdout || '');
    process.exit(result.status ?? 1);
  }

  const [packInfo] = JSON.parse(result.stdout);
  const actualFiles = (packInfo?.files ?? []).map((entry) => entry.path).sort();
  if (JSON.stringify(actualFiles) !== JSON.stringify(expectedFiles)) {
    console.error(`Unexpected npm pack file list:\n  expected: ${expectedFiles.join(', ')}\n  actual:   ${actualFiles.join(', ')}`);
    process.exit(1);
  }

  console.log(`npm pack check ok: ${packInfo.name}@${packInfo.version} (${actualFiles.length} files, ${packInfo.size} bytes)`);
} finally {
  if (ownCacheDir) {
    rmSync(ownCacheDir, {recursive: true, force: true});
  }
}
