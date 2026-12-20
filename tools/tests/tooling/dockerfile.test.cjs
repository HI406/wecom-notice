'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const root = path.resolve(__dirname, '../../..');
const source = fs.readFileSync(path.join(root, 'Dockerfile'), 'utf8').replace(/\r\n/g, '\n');
const lines = source.split('\n').map((line) => line.trim());
const finalStage = source.slice(source.lastIndexOf('\nFROM ')).split('\n');

test('运行时镜像：COPY --chown 单层写入二进制，不递归 chown 复制整份文件', () => {
  const copies = lines.filter((line) => line.startsWith('COPY --from=builder'));
  assert.equal(copies.length, 1);
  assert.match(copies[0], /^COPY --from=builder --chown=app:app \/out\/wecom-notice \/app\/wecom-notice$/);
  const runtimeRuns = finalStage.filter((line) => /^RUN\b/i.test(line));
  assert.ok(runtimeRuns.includes('RUN install -d -o app -g app -m 0750 /app/data'), '运行时阶段应独立创建并授权数据目录');
  for (const command of runtimeRuns) assert.doesNotMatch(command, /\bchown\b/i, '运行时阶段不能再用 chown 重写二进制层: ' + command);
  assert.ok(lines.includes('RUN install -d -o app -g app -m 0750 /app/data'), '应仅创建并授权数据目录');
});

test('运行时镜像：继续以非 root、独立数据卷与健康检查运行', () => {
  assert.match(source, /\nUSER app\n/);
  assert.match(source, /\nVOLUME \["\/app\/data"\]\n/);
  assert.match(source, /\nHEALTHCHECK[^\n]*\\\n\s+CMD wget -q -O - http:\/\/127\.0\.0\.1:8080\/healthz/);
  assert.match(source, /\nENTRYPOINT \["\/app\/wecom-notice"\]\s*$/);
});
