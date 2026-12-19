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

function runPackCheck() {
  const binMode = statSync(join(repositoryRoot, 'bin/envalign.js')).mode;
  if (process.platform !== 'win32' && (binMode & 0o111) === 0) {
    throw new Error('bin/envalign.js must be executable');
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
      if (result.stderr) {
        process.stderr.write(result.stderr);
      }
      if (result.stdout) {
        process.stdout.write(result.stdout);
      }
      throw new Error(`npm pack --dry-run failed with exit code ${result.status ?? 1}`);
    }

    const [packInfo] = JSON.parse(result.stdout);
    const actualFiles = (packInfo?.files ?? []).map((entry) => entry.path).sort();
    if (JSON.stringify(actualFiles) !== JSON.stringify(expectedFiles)) {
      throw new Error(
        `Unexpected npm pack file list:\n  expected: ${expectedFiles.join(', ')}\n  actual:   ${actualFiles.join(', ')}`,
      );
    }

    console.log(`npm pack check ok: ${packInfo.name}@${packInfo.version} (${actualFiles.length} files, ${packInfo.size} bytes)`);
  } finally {
    if (ownCacheDir) {
      rmSync(ownCacheDir, {recursive: true, force: true});
    }
  }
}

try {
  runPackCheck();
} catch (error) {
  console.error(error.message);
  process.exitCode = 1;
}
