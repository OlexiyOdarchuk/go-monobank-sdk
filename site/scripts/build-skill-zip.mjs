// Packs skills/monobank into public/monobank-skill.zip, for the "Use with AI" page.
//
// The zip holds one folder, `monobank/` (SKILL.md and references/), so unpacking it into
// `.claude/skills/` or `.agents/skills/` gives the folder an assistant loads. Written by
// hand with Node's zlib (a zip is a few headers around deflated files), because one small
// file does not justify a dependency. File times are fixed, so the same files give the
// same zip.
import { crc32, deflateRawSync } from 'node:zlib';
import { mkdir, readFile, readdir, writeFile } from 'node:fs/promises';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const site = join(dirname(fileURLToPath(import.meta.url)), '..');
const skill = join(site, '..', 'skills', 'monobank');

/** Files of the skill, as [name inside the zip, contents]. */
async function collect(dir, prefix) {
  const found = [];
  for (const entry of (await readdir(dir, { withFileTypes: true })).sort((a, b) => a.name.localeCompare(b.name))) {
    if (entry.isDirectory()) found.push(...(await collect(join(dir, entry.name), `${prefix}${entry.name}/`)));
    else found.push([`${prefix}${entry.name}`, await readFile(join(dir, entry.name))]);
  }
  return found;
}

const DOS_TIME = 0; // 00:00:00
const DOS_DATE = (30 << 9) | (1 << 5) | 1; // 2010-01-01: a fixed date

function zip(files) {
  const parts = [];
  const central = [];
  let offset = 0;
  for (const [name, data] of files) {
    const nameBytes = Buffer.from(name, 'utf8');
    const packed = deflateRawSync(data, { level: 9 });
    const crc = crc32(data);
    const local = Buffer.alloc(30);
    local.writeUInt32LE(0x04034b50, 0);
    local.writeUInt16LE(20, 4); // version needed
    local.writeUInt16LE(0x0800, 6); // flags: names are UTF-8
    local.writeUInt16LE(8, 8); // method: deflate
    local.writeUInt16LE(DOS_TIME, 10);
    local.writeUInt16LE(DOS_DATE, 12);
    local.writeUInt32LE(crc, 14);
    local.writeUInt32LE(packed.length, 18);
    local.writeUInt32LE(data.length, 22);
    local.writeUInt16LE(nameBytes.length, 26);
    parts.push(local, nameBytes, packed);

    const entry = Buffer.alloc(46);
    entry.writeUInt32LE(0x02014b50, 0);
    entry.writeUInt16LE((3 << 8) | 20, 4); // made by: Unix, 2.0
    entry.writeUInt16LE(20, 6);
    entry.writeUInt16LE(0x0800, 8);
    entry.writeUInt16LE(8, 10);
    entry.writeUInt16LE(DOS_TIME, 12);
    entry.writeUInt16LE(DOS_DATE, 14);
    entry.writeUInt32LE(crc, 16);
    entry.writeUInt32LE(packed.length, 20);
    entry.writeUInt32LE(data.length, 24);
    entry.writeUInt16LE(nameBytes.length, 28);
    entry.writeUInt32LE(((0o100644 << 16) >>> 0), 38); // -rw-r--r--
    entry.writeUInt32LE(offset, 42);
    central.push(entry, nameBytes);
    offset += local.length + nameBytes.length + packed.length;
  }
  const directory = Buffer.concat(central);
  const end = Buffer.alloc(22);
  end.writeUInt32LE(0x06054b50, 0);
  end.writeUInt16LE(files.length, 8);
  end.writeUInt16LE(files.length, 10);
  end.writeUInt32LE(directory.length, 12);
  end.writeUInt32LE(offset, 16);
  return Buffer.concat([...parts, directory, end]);
}

export async function buildSkillZip() {
  const files = await collect(skill, 'monobank/');
  const out = join(site, 'public', 'monobank-skill.zip');
  await mkdir(dirname(out), { recursive: true });
  await writeFile(out, zip(files));
  return files.length;
}

// Run directly: `node scripts/build-skill-zip.mjs`.
if (process.argv[1] === fileURLToPath(import.meta.url)) {
  console.log(`monobank-skill.zip: ${await buildSkillZip()} files`);
}
