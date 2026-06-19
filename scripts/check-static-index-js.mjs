import fs from 'node:fs';
import vm from 'node:vm';

const file = 'internal/chatlog/http/static/index.htm';
const html = fs.readFileSync(file, 'utf8');
const scripts = [...html.matchAll(/<script\b(?![^>]*\bsrc=)[^>]*>([\s\S]*?)<\/script>/gi)];

if (scripts.length === 0) {
  throw new Error(`No inline scripts found in ${file}`);
}

scripts.forEach((match, index) => {
  new vm.Script(match[1], { filename: `${file}#inline-script-${index + 1}` });
});

console.log(`Parsed ${scripts.length} inline script(s) from ${file}`);
