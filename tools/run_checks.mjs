#!/usr/bin/env node
// Cross-platform runner for the dependency-free Node contract tests in tools/tests.
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
function findTests(dir) {
  const files = [];
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) files.push(...findTests(full));
    else if (entry.isFile() && entry.name.endsWith('.test.cjs')) files.push(full);
  }
  return files.sort();
}
const files = findTests(path.join(root, 'tools', 'tests'));
if (!files.length) { console.error('没有找到测试文件'); process.exit(1); }
console.log('Node ' + process.version + '；发现 ' + files.length + ' 个测试文件');
// Each file uses node:test's in-process API. Running the files one by one
// avoids nested test-runner IPC and works in restricted Windows sandboxes too.
for (const file of files) {
  console.log('\n── ' + path.relative(root, file));
  const result = spawnSync(process.execPath, [file], { cwd: root, stdio: 'inherit' });
  if (result.error) { console.error(result.error.message); process.exit(1); }
  if (result.status !== 0) process.exit(result.status ?? 1);
}
