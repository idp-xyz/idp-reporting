// A stand-in for PHI (L2, L3, L4, docs/L4_SCOPE.md) for the console's tests: it answers what the labels page's steps need and is not PHI. Its picture
// is a frame with some bars whatever the label says. How a label looks and whether PHI takes it, only a real PHI knows
// (scripts/check_labels_phi.py asks one).
//
// Usage: REPORTING_DEMO_PHI_KEY=... node scripts/phi_stand_in.mjs --port N     (loopback only; or import standIn)
import {createServer} from 'node:http';
import {crc32, deflateSync} from 'node:zlib';

const LANGUAGES = ['zpl', 'tspl'];
const CAPABILITIES = {
  source_format: 'phi-node-ir',
  compiler_version: 'phi-node-ir/v1',
  unit: '0.01mm',
  dpi: [203, 300],
  rotations: [0, 90, 180, 270],
  output_formats: LANGUAGES,
  max_image_bytes: 1 << 20,
  node_types: ['text', 'barcode', 'qr', 'image', 'line', 'rect', 'group'].map(type => ({
    type,
    output_formats: LANGUAGES,
  })),
  // One that only one of the languages has, and one that the console has no name for.
  symbologies: [
    ['ean13', 'linear', '12 digits, or 13 with the right check digit'],
    ['code128', 'linear', 'printable ASCII'],
    ['code39', 'linear', 'capital letters and digits'],
    ['codabar', 'linear', 'digits', ['zpl']],
    ['newcode', 'linear', 'words of the stand-in'],
    ['qrcode', 'matrix', 'any text'],
    ['datamatrix', 'matrix', 'printable ASCII'],
  ].map(([id, kind, data, output_formats = LANGUAGES]) => ({id, kind, data, output_formats})),
};

function picture(width, height) {
  const chunk = (type, data) => {
    const out = Buffer.alloc(12 + data.length);
    out.writeUInt32BE(data.length);
    out.write(type, 4, 'latin1');
    data.copy(out, 8);
    out.writeUInt32BE(crc32(out.subarray(4, 8 + data.length)), 8 + data.length);
    return out;
  };
  const rows = Buffer.alloc((width + 1) * height, 255),
    head = Buffer.alloc(13);
  for (let y = 0; y < height; y++) {
    rows[y * (width + 1)] = 0;
    for (let x = 0; x < width; x++) {
      const frame = x < 3 || y < 3 || x >= width - 3 || y >= height - 3,
        bar = x > width / 4 && x < width / 2 && y > height / 4 && y < height / 2 && x % 7 < 3;
      if (frame || bar) rows[y * (width + 1) + 1 + x] = 0;
    }
  }
  head.writeUInt32BE(width, 0);
  head.writeUInt32BE(height, 4);
  head[8] = 8; // a byte a pixel, grey
  return Buffer.concat([
    Buffer.from('\x89PNG\r\n\x1a\n', 'latin1'),
    chunk('IHDR', head),
    chunk('IDAT', deflateSync(rows)),
    chunk('IEND', Buffer.alloc(0)),
  ]);
}

// Two printers at the site "default", one of them on a computer that is off, of which it is not known what it speaks; and one at another site.
const PRINTERS = [
  ['pc-1', 'Zebra', '一号门 Zebra', 'default', 'online', 'zpl'],
  ['pc-2', 'Old', '旧打印机', 'default', 'offline', ''],
  ['pc-9', 'Office', '办公室', 'elsewhere', 'online', 'zpl'],
].map(([device_id, printer_id, display_name, site_id, device_status, label_language]) => ({
  ...{device_id, printer_id, display_name, site_id},
  ...{device_status, label_language},
}));

// state steers it: away (no answer of use), lost (it takes a print and does not say so), deny (its words for a picture), refuse (its words for
// a print), stage and hold (what becomes of the next prints), look (how long a picture takes), printers. drawn lists the pictures that were
// asked for, jobs the prints, each key once, the newest first.
export function standIn(key) {
  const state = {
      away: false,
      lost: false,
      refuse: '',
      deny: '',
      stage: 'SENT',
      hold: '',
      look: 0,
      printers: PRINTERS,
      drawn: [],
      jobs: [],
    },
    png = picture(480, 400),
    sleep = ms => new Promise(done => setTimeout(done, ms));
  const server = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    const answer = (status, value) => {
      res.writeHead(status, {'Content-Type': 'application/json'});
      res.end(JSON.stringify(value));
    };
    if (state.away) return answer(503, {});
    if (req.headers['x-api-key'] !== key) return answer(401, {});
    if (req.url === '/v1/label-capabilities') return answer(200, CAPABILITIES);
    if (req.url === '/v1/previews') {
      const asked = JSON.parse(body);
      state.drawn.push(asked.output_format + ' ' + JSON.stringify(asked.parameters));
      await sleep(state.look);
      if (state.deny) return answer(422, {error: {code: 'REFUSED', message: state.deny}});
      res.writeHead(200, {'Content-Type': 'image/png'});
      return res.end(png);
    }
    if (req.url === '/v1/printers') return answer(200, state.printers);
    if (req.url === '/v1/jobs' && req.method === 'POST') {
      const asked = JSON.parse(body);
      if (state.refuse) return answer(422, {error: {code: 'REFUSED', message: state.refuse}});
      let job = state.jobs.find(j => j.idempotency_key === asked.idempotency_key);
      if (!job) {
        const more = {id: 'job-' + (state.jobs.length + 1), created_at: new Date().toISOString()};
        job = {...asked, ...more, stage: state.stage, execution: {hold_reason: state.hold}};
        state.jobs.unshift(job);
      }
      return state.lost ? answer(504, {}) : answer(202, job);
    }
    if (req.url.startsWith('/v1/jobs?')) {
      const part = new URL(req.url, 'http://phi').searchParams.get('q');
      return answer(
        200,
        state.jobs.filter(j => j.idempotency_key.includes(part))
      );
    }
    answer(404, {});
  });
  return {
    state,
    png,
    listen: port => new Promise(done => server.listen(port, '127.0.0.1', () => done(server.address().port))),
    close() {
      server.close();
      server.closeAllConnections();
    },
  };
}

if (import.meta.main) {
  const at = process.argv.indexOf('--port'),
    key = process.env.REPORTING_DEMO_PHI_KEY;
  if (at < 0 || !key) {
    console.error('usage: REPORTING_DEMO_PHI_KEY=... node scripts/phi_stand_in.mjs --port N');
    process.exit(2);
  }
  console.log('listening on 127.0.0.1:' + (await standIn(key).listen(Number(process.argv[at + 1]))));
}
