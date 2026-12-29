// Optional DOM regression test: put jsdom@24 on NODE_PATH, then run
// node --test cmd/dblens-mcp/testdata/audit_viewer_time.test.cjs
const assert = require('node:assert/strict');
const { execFileSync } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const test = require('node:test');
const { JSDOM } = require('jsdom');

// Include both sides of the 5m boundary, a UTC midnight and a second page.
const latest = Date.parse('2026-12-20T00:01:00.123Z');
const offsets = [0, 1, 124, 300000, 300001, 900000, 3600000, 21600000, 86400000, 604800000,
  ...Array.from({ length: 20 }, (_, i) => 604800001 + i * 1000)];
const events = offsets.map((offset, i) => JSON.stringify({
  v: 3, timestamp: new Date(latest - offset).toISOString(), seq: i + 1,
  run_id: `${String(Math.floor(i / 4)).padStart(8, '0')}-5f3a-7fef-8dd7-bc689964d033`,
  client: 'demo', source: 'mysql-dev', rows: 0, duration_ms: i + 1,
  ...(i % 2 ? { tool: 'query', ok: false, error: 'database_error' } : { tool: 'list_tables', ok: true }),
}));

function viewer(t, { limit = 50, lines = events, savedZone, beforeParse, transform = html => html } = {}) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'audit-viewer-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  fs.writeFileSync(path.join(dir, 'events.jsonl'), lines.join('\n'));
  const report = path.join(dir, 'report.html');
  execFileSync('go', ['run', '.', 'audit-viewer', '-open=false', '-dir', dir, '-output', report,
    '-max-events', String(limit)], { cwd: path.join(__dirname, '../../..') });
  const { window } = new JSDOM(transform(fs.readFileSync(report, 'utf8')), {
    ...(savedZone && { url: 'https://report.test/' }),
    beforeParse(win) {
      win.Date.now = () => latest;
      if (savedZone) win.localStorage.setItem('dblens.auditViewer.timeZone', savedZone);
      beforeParse?.(win);
    },
    runScripts: 'dangerously', // Only our generated fixture; external resources stay disabled.
  });
  t.after(() => window.close());
  const id = key => window.document.getElementById(key);
  const click = selector => window.document.querySelector(selector).click();
  function range(name) {
    if (id('menu-time').hidden) click('#range-trigger');
    assert.equal(id('menu-time').hidden, false);
    click(`[data-range="${name}"]`);
    assert.equal(id('menu-time').hidden, true);
  }
  function check(total, details = total) {
    assert.equal(id('kpi-total').textContent, String(total));
    assert.equal(id('stat-kpi-total').textContent, String(total));
    const buckets = id('table-time-view').querySelectorAll('tbody tr');
    assert.equal(Array.from(buckets).reduce((n, tr) => n + Number(tr.cells[1].textContent), 0), total);
    assert.equal(id('audit-table-body').querySelectorAll('[data-row-index]').length, Math.min(20, details));
    assert.equal(id('table-count-label').textContent, details ? `Showing 1–${Math.min(20, details)} of ${details}` : 'Showing 0 of 0');
  }
  return { window, id, click, range, check };
}

test('event drawer keeps missing fields out of raw and copied JSON and preserves false and zero', t => {
  const lines = [events[0], events[1], JSON.stringify({
    ...JSON.parse(events[2]), tool: 'query', operation: 'SELECT', sql_risk: 'read_only',
    truncated: false, response_bytes: 100, truncation_reasons: [], truncated_cell_count: 0, duration_ms: 0,
  })];
  let copied;
  const { id, click } = viewer(t, { lines, beforeParse(win) {
    win.navigator.clipboard = { async writeText(text) { copied = text; } };
  } });
  for (const [index, line] of lines.entries()) {
    const event = JSON.parse(line);
    click(`tr[data-row-index="${index}"]`);
    assert.equal(id('drawer-schema').textContent, String(event.v));
    assert.equal(id('drawer-run-id').textContent, event.run_id);
    assert.equal(id('drawer-operation').textContent, event.operation ?? '-');
    assert.equal(id('drawer-truncated').textContent, String(event.truncated ?? '—'));
    assert.equal(id('drawer-error').textContent, event.error ?? '-');
    assert.equal(id('drawer-rows').textContent, '0');
    assert.equal(id('drawer-duration').textContent, String(event.duration_ms));
    const raw = id('drawer-raw-json').textContent;
    assert.deepEqual(JSON.parse(raw), event);
    click('#copy-json-btn');
    assert.equal(copied, raw);
    click('#drawer-close-btn');
  }
});

test('SQL preview, drawer and clipboard preserve text without interpreting markup', t => {
  const sql = `SELECT '<b>Hello</b> & "world"'\nAS message`;
  const query = { ...JSON.parse(events[1]), record_sql: true, sql, sql_risk: 'read_only', operation: 'SELECT' };
  const lines = [
    JSON.stringify(query), events[2], events[3],
    JSON.stringify({ ...JSON.parse(events[5]), record_sql: true }),
  ];
  let copied;
  const { id, click } = viewer(t, { lines, beforeParse(win) {
    win.navigator.clipboard = { async writeText(text) { copied = text; } };
  } });
  const table = id('audit-table-body');
  const headers = [...id('events-scroll').querySelectorAll('thead th')].map(th => th.textContent.trim());
  const first = table.rows[0];
  const preview = first.cells[headers.indexOf('SQL')];
  assert.equal(first.cells[headers.indexOf('Risk')].textContent, 'read_only');
  assert.equal(preview.textContent, sql.split('\n')[0]);
  assert.ok(first.textContent.includes(query.run_id));
  first.click();
  assert.equal(id('drawer-sql').textContent, sql);
  assert.equal(JSON.parse(id('drawer-raw-json').textContent).sql, sql);
  for (const box of [preview, id('drawer-sql'), id('drawer-raw-json')]) {
    assert.equal(box.querySelector('b'), null);
  }
  click('#copy-sql-btn');
  assert.equal(copied, sql);
  for (const [index, message] of ['该工具无 SQL 入参', 'record_sql 未开启', '本次无 SQL 入参'].entries()) {
    click('#drawer-close-btn');
    table.rows[index + 1].click();
    assert.equal(id('drawer-sql').textContent, message);
  }
});

test('copy waits for the clipboard and offers manual copying on rejection or missing API', async t => {
  const { window, id, click } = viewer(t, { lines: events.slice(0, 2) });
  click('#audit-table-body tr');
  const icon = button => id(button).querySelector('.material-symbols-outlined').textContent;
  let resolveWrite;
  window.navigator.clipboard = { writeText: () => new Promise(resolve => { resolveWrite = resolve; }) };
  click('#copy-run-btn');
  assert.equal(icon('copy-run-btn'), 'content_copy');
  resolveWrite();
  await new Promise(setImmediate);
  assert.equal(icon('copy-run-btn'), 'check');

  window.navigator.clipboard.writeText = async () => { throw new Error('Permission denied'); };
  click('#copy-run-btn');
  await new Promise(setImmediate);
  assert.equal(icon('copy-run-btn'), 'content_copy');
  assert.match(id('copy-error').textContent, /copy manually/i);
  click('#drawer-close-btn');
  click('tr[data-row-index="1"]');
  assert.equal(id('copy-error').textContent, '');

  delete window.navigator.clipboard;
  click('#copy-json-btn');
  assert.equal(icon('copy-json-btn'), 'content_copy');
  assert.match(id('copy-error').textContent, /copy manually/i);
});

test('statistics treats tool names as text in charts, tooltips, tables and filters', t => {
  const tool = `<b>query</b> & "read" 'demo'`;
  // The reader rejects markup in tool labels; inject it into the synthetic report to test rendering independently.
  const { window, id, click } = viewer(t, { lines: events.slice(0, 2), transform: html =>
    html.replaceAll('"list_tables"', JSON.stringify(tool).replaceAll('<', '\\u003c')) });
  click('#tab-btn-statistics');
  const stats = id('tab-panel-statistics');
  const items = Array.from(stats.querySelectorAll('[data-tool]')).filter(el => el.dataset.tool === tool);
  assert.equal(items.length, 4); // Calls chart and table, success rates, tool summary.
  for (const item of items) {
    assert.equal(item.querySelector('b'), null);
    assert.ok(item.textContent.includes(tool));
  }
  const target = items.find(el => el.matches('button')).querySelector('span');
  function hover(el, title) {
    el.dispatchEvent(new window.MouseEvent('mouseover', { bubbles: true }));
    assert.equal(id('stat-tooltip').hidden, false);
    assert.equal(id('stat-tooltip-title').textContent, title);
    assert.match(id('stat-tooltip-value').textContent, /calls/);
    el.dispatchEvent(new window.MouseEvent('mouseout', { bubbles: true }));
    assert.equal(id('stat-tooltip').hidden, true);
  }
  hover(target, tool);
  hover(id('chart-duration-view').querySelector('span'), '0-10ms');
  const point = id('chart-time-view').querySelector('circle');
  hover(point, id('table-time-view').querySelector('td').title);
  target.click();
  assert.equal(id('tab-panel-events').hidden, false);
  assert.equal(id('label-tool').textContent, tool);
  assert.equal(id('audit-table-body').rows.length, 1);
});

test('event rows share the remaining height by selected page size, not result count', t => {
  // jsdom has no layout engine. Supply the scrollport and sticky header measurements.
  const observed = new Map();
  const { window, id, click, range } = viewer(t, {
    beforeParse(win) {
      win.ResizeObserver = class {
        constructor(callback) { this.observe = el => observed.set(el, callback); }
      };
    },
  });
  const scroll = id('events-scroll');
  assert.equal(scroll.contains(id('page-next-btn')), false);
  const header = scroll.querySelector('thead th');
  assert.equal(window.getComputedStyle(header).position, 'sticky');
  let height = 1040;
  Object.defineProperty(scroll, 'clientHeight', { get: () => height });
  header.getBoundingClientRect = () => ({ height: 40 });
  const rowHeight = () => scroll.style.getPropertyValue('--event-row-height');
  observed.get(scroll)();
  assert.equal(rowHeight(), '50px');
  click('#page-next-btn');
  assert.equal(id('table-count-label').textContent, 'Showing 21–30 of 30');
  height = 950;
  observed.get(scroll)();
  assert.equal(rowHeight(), '45.5px');
  assert.equal(id('table-count-label').textContent, 'Showing 21–30 of 30');
  range('5m');
  assert.equal(id('audit-table-body').rows.length, 4);
  observed.get(scroll)();
  assert.equal(rowHeight(), '45.5px');
  click('[data-page-size="50"]');
  assert.equal(rowHeight(), '38px');
  height = 3540;
  observed.get(scroll)();
  assert.equal(rowHeight(), '60px');
  click('[data-page-size="100"]');
  assert.equal(rowHeight(), '38px');
  click('#tab-btn-statistics');
  height = 0;
  observed.get(scroll)();
  assert.equal(rowHeight(), '38px');
  height = 4040;
  click('#tab-btn-events');
  observed.get(scroll)();
  assert.equal(rowHeight(), '40px');
  header.getBoundingClientRect = () => ({ height: 60 });
  observed.get(header)();
  assert.equal(rowHeight(), '39.8px');
});

test('time presets, pagination, combined filters and inclusive custom UTC seconds', t => {
  const { window, id, click, range, check } = viewer(t, { savedZone: 'UTC' });
  click('#tab-btn-statistics');
  check(30);
  click('#tab-btn-events');
  click('#page-next-btn');
  assert.equal(id('table-count-label').textContent, 'Showing 21–30 of 30');
  range('5m');
  click('#tab-btn-statistics');
  check(4);
  assert.equal(id('range-label').textContent, 'Last 5 minutes');
  assert.equal(id('range-trigger').title, '2026-12-19 23:56:00 — 2026-12-20 00:01:00 UTC');
  assert.equal(id('sidebar-run-count').textContent, '1 run');
  assert.equal(id('sidebar-tool-count').textContent, '2 tools');
  assert.equal(id('sidebar-error-count').textContent, '1 type');
  assert.ok(id('sidebar-run').textContent.includes(JSON.parse(events[0]).run_id.slice(0, 23) + '...'));
  assert.equal(id('sidebar-error').textContent, 'database_error2');
  assert.match(id('sidebar-tool').textContent, /list_tables2/);
  for (const [name, n] of Object.entries({ '15m': 6, '30m': 6, '1h': 7, '3h': 7, '6h': 8, '12h': 8, '24h': 9, '7d': 10, All: 30 })) {
    range(name);
    check(n);
  }
  click('[data-filter-key="tool"][data-filter-value="query"]');
  range('5m');
  check(2);
  assert.match(id('range-trigger').title, /00:01:00 UTC$/);
  click('#range-trigger');
  click('#filter-search');
  check(2);
  function apply(from, to) {
    id('range-from').value = `2026-12-20T${from}`;
    id('range-to').value = `2026-12-20T${to}`;
    id('range-to').dispatchEvent(new window.Event('input', { bubbles: true }));
    id('range-form').requestSubmit();
  }
  click('#range-trigger');
  apply('00:01:00', '00:00:00');
  assert.match(id('range-error').textContent, /at or after/);
  assert.equal(id('menu-time').hidden, false);
  check(2);
  apply('00:01:00', '00:01:00');
  check(1);
  assert.equal(id('range-label').textContent, '00:01:00 – 00:01:00');
  click('#range-trigger');
  apply('01:01:00', '01:02:00');
  check(0);
  assert.equal(id('range-empty').hidden, false);
  click('#range-empty button');
  check(15); // All times, still limited to query.
  click('#clear-filters-btn');
  check(30);
});

test('capped details do not reduce unfiltered statistics or create phantom pages', t => {
  const { click, range, check } = viewer(t, { limit: 3 });
  click('#tab-btn-statistics');
  check(30, 3);
  range('7d');
  check(3);
  range('All');
  check(30, 3);
});

test('empty logs have no invented time window', t => {
  const { window, id, click, check } = viewer(t, { lines: [] });
  click('#tab-btn-statistics');
  check(0);
  assert.equal(id('range-trigger').title, 'No events in report');
  assert.ok(id('range-trigger').disabled);
});

test('one filter row, exclusive menus, searchable presets and draft-safe theme changes', t => {
  const { window, id, click, range } = viewer(t);
  const row = id('filter-row');
  assert.equal(id('filter-search').placeholder, 'Search run, tool, error...');
  assert.deepEqual([...row.querySelectorAll('[data-dropdown]')].map(el => el.dataset.dropdown),
    ['tool', 'status', 'truncated', 'error', 'run', 'client', 'time']);
  assert.ok(row.contains(id('clear-filters-btn')));
  assert.equal(id('sidebar-toggle').getAttribute('aria-expanded'), 'false');
  click('#sidebar-toggle');
  assert.equal(id('sidebar-toggle').getAttribute('aria-expanded'), 'true');
  click('#sidebar-toggle');
  assert.equal(id('sidebar-toggle').getAttribute('aria-expanded'), 'false');
  assert.equal(id('range-label').textContent, 'All time');
  click('[data-dropdown="client"] > button');
  assert.equal(id('menu-client').hidden, false);
  click('#range-trigger');
  assert.equal(id('menu-client').hidden, true);
  assert.equal(window.document.activeElement, id('range-search'));
  function search(value) {
    id('range-search').value = value;
    id('range-search').dispatchEvent(new window.Event('input'));
    return [...id('range-options').children].filter(el => !el.hidden).map(el => el.dataset.range);
  }
  assert.deepEqual(search('hours'), ['3h', '6h', '12h', '24h']);
  assert.deepEqual(search('nonexistent'), []);
  assert.equal(id('range-no-match').hidden, false);
  assert.deepEqual(search('30m'), ['30m']);
  range('30m');
  click('#range-trigger');
  assert.equal(id('range-from').value, 'now-30m');
  assert.equal(id('range-to').value, 'now');
  assert.equal(id('range-search').value, '');
  assert.equal(id('range-options').querySelector('[aria-pressed=true]').dataset.range, '30m');
  id('range-from').value = 'now-2h';
  for (const mode of ['light', 'dark']) {
    click(`#theme-${mode}-btn`);
    assert.equal(window.document.documentElement.classList.contains('dark'), mode === 'dark');
    assert.equal(id('menu-time').hidden, false);
    assert.equal(id('range-from').value, 'now-2h');
  }
  window.document.dispatchEvent(new window.KeyboardEvent('keydown', { key: 'Escape' }));
  assert.equal(id('menu-time').hidden, true);
  assert.equal(window.document.activeElement, id('range-trigger'));
  click('#range-trigger');
  assert.equal(id('range-from').value, 'now-30m');
  click('[data-dropdown="tool"] > button');
  assert.equal(id('menu-time').hidden, true);
  assert.equal(id('menu-tool').hidden, false);
  click('#filter-search');
  assert.equal(id('menu-tool').hidden, true);
});

test('relative expressions, invalid input, millisecond precision and UTC calendar selection', t => {
  const { window, id, click, check } = viewer(t, { savedZone: 'UTC' });
  click('#tab-btn-statistics');
  click('#range-trigger');
  function apply(from, to) {
    id('range-from').value = from;
    id('range-to').value = to;
    id('range-form').requestSubmit();
  }
  for (const invalid of ['2026-02-30 00:00:00', 'now-1x', 'now+1h', '', '2026-12-19 24:00:00']) {
    apply(invalid, 'now');
    assert.equal(id('range-error').hidden, false);
    assert.equal(id('menu-time').hidden, false);
    check(30);
  }
  apply('now-5m', 'now');
  check(4);
  assert.equal(id('range-label').textContent, 'Last 5 minutes');
  click('#range-trigger');
  apply('now-5m', 'now-1s');
  check(1);
  assert.equal(id('range-label').textContent, 'Dec 19 – Dec 20');
  click('#range-trigger');
  assert.equal(id('range-to').value, 'now-1s');
  apply('2026-12-20 00:01:00.122', '2026-12-20 00:01:00.122');
  check(1);
  click('#range-trigger');
  for (const key of ['from', 'to']) {
    click(`[data-calendar="${key}"]`);
    const input = id(`calendar-${key}`);
    input.value = '2026-12-20T00:01:00';
    input.dispatchEvent(new window.Event('input', { bubbles: true }));
    assert.equal(id(`range-${key}`).value, '2026-12-20 00:01:00');
  }
  id('range-form').requestSubmit();
  check(2);
  click('#clear-filters-btn');
  check(30);
  assert.equal(id('range-label').textContent, 'All time');
});

test('Apply re-evaluates unchanged relative bounds against the browser clock', t => {
  const { window, id, click, range } = viewer(t, { savedZone: 'UTC' });
  range('5m');
  window.Date.now = () => latest + 10 * 60000;
  click('#range-trigger');
  id('range-from').value = 'now-2m';
  id('range-form').requestSubmit();
  assert.equal(id('range-error').hidden, true);
  assert.equal(id('range-trigger').title, '2026-12-20 00:09:00 — 2026-12-20 00:11:00 UTC');
  assert.equal(id('kpi-total').textContent, '0');
  window.Date.now = () => latest + 11 * 60000;
  click('#range-trigger');
  id('range-form').requestSubmit();
  assert.equal(id('range-trigger').title, '2026-12-20 00:10:00 — 2026-12-20 00:12:00 UTC');
});

test('time menu aligns to the trigger, flips above it and stays inside the viewport', t => {
  const { window, id, click } = viewer(t);
  const menu = id('menu-time');
  // jsdom has no layout engine. Supply the dimensions measured by the positioner.
  Object.defineProperties(menu, {
    offsetWidth: { value: 540 }, offsetHeight: { value: 360 }, scrollHeight: { value: 358 },
  });
  window.innerWidth = 1000;
  window.innerHeight = 700;
  id('filter-row').getBoundingClientRect = () => ({ left: 24, right: 976 });
  id('range-trigger').getBoundingClientRect = () => ({ left: 740, right: 880, top: 130, bottom: 162 });
  click('#range-trigger');
  assert.equal(menu.style.left, '340px');
  assert.equal(menu.style.top, '166px');
  id('range-trigger').getBoundingClientRect = () => ({ left: 120, right: 260, top: 600, bottom: 632 });
  window.dispatchEvent(new window.Event('resize'));
  assert.equal(menu.style.top, '236px');
  assert.equal(menu.style.left, '8px');
  id('range-trigger').getBoundingClientRect = () => ({ left: -200, right: -60, top: 130, bottom: 162 });
  id('filter-row').dispatchEvent(new window.Event('scroll'));
  assert.equal(menu.hidden, true);
});

test('browser default, searchable zone menu, localized timestamps and original JSON', t => {
  const { window, id, click } = viewer(t); // Opaque origin: localStorage unavailable.
  const browser = window.Intl.DateTimeFormat().resolvedOptions().timeZone;
  assert.equal(id('zone-hint').textContent, browser);
  assert.match(id('zone-label').textContent, /^Browser time/);
  const first = () => id('audit-table-body').querySelector('tr td span');
  const expected = new Date(latest - new Date(latest).getTimezoneOffset() * 60000);
  assert.equal(first().textContent, expected.toISOString().slice(0, 19).replace('T', ' '));
  click('#range-trigger');
  click('#zone-trigger');
  assert.equal(window.document.activeElement, id('zone-search'));
  assert.equal(id('zone-options').querySelector('[aria-pressed=true]').dataset.zone, 'browser');
  window.document.dispatchEvent(new window.KeyboardEvent('keydown', { key: 'Escape' }));
  assert.equal(id('zone-panel').hidden, true);
  assert.equal(id('menu-time').hidden, false);
  click('#zone-trigger');
  id('zone-search').value = 'shanghai';
  id('zone-search').dispatchEvent(new window.Event('input', { bubbles: true }));
  assert.equal(id('zone-options').querySelectorAll('button:not([hidden])').length, 1);
  click('[data-zone="Asia/Shanghai"]');
  assert.equal(id('zone-panel').hidden, true);
  assert.equal(id('time-heading').textContent, 'Time (UTC+08:00)');
  assert.equal(id('range-to').value, '2026-12-20 08:01:00');
  assert.equal(id('range-latest').textContent, '2026-12-20 08:01:00 Asia/Shanghai');
  assert.match(id('generated-at').textContent, / [0-9:]{8} Asia\/Shanghai$/);
  assert.equal(first().textContent, '2026-12-20 08:01:00');
  assert.match(first().title, /08:01:00\.123\nAsia\/Shanghai \(UTC\+08:00\)/);
  assert.match(first().title, /Original: 2026-12-20T00:01:00\.123Z/);
  click('#audit-table-body tr');
  assert.equal(id('drawer-timestamp').textContent, '2026-12-20 08:01:00 Asia/Shanghai');
  assert.equal(JSON.parse(id('drawer-raw-json').textContent).timestamp, new Date(latest).toISOString());
});

test('zone changes preserve instants, drafts, statistics, exact milliseconds and preferences', t => {
  const { id, click, window, check, range } = viewer(t, { savedZone: 'Asia/Shanghai' });
  click('#tab-btn-statistics');
  const firstBucket = () => id('table-time-view').querySelector('tbody tr td').textContent;
  assert.equal(firstBucket(), '2026-12-13 08:00:41');
  click('#range-trigger');
  click('[data-calendar="to"]');
  assert.equal(id('calendar-to').value, '2026-12-20T08:01');
  id('range-from').value = '2026-12-20 08:01:00.122';
  id('range-to').value = '2026-12-20 08:01:00.122';
  id('range-form').requestSubmit();
  check(1);
  click('#range-trigger');
  click('#zone-trigger');
  click('[data-zone="America/New_York"]');
  assert.equal(id('range-from').value, '2026-12-19 19:01:00.122');
  assert.equal(id('range-label').textContent, '19:01:00 – 19:01:00');
  assert.equal(id('time-heading').textContent, 'Time (America/New_York)');
  assert.equal(id('chart-zone').textContent, 'America/New_York');
  assert.equal(id('range-latest').textContent, '2026-12-19 19:01:00 America/New_York');
  assert.equal(firstBucket(), '2026-12-19 19:01:00');
  check(1);
  id('range-form').requestSubmit();
  check(1);
  click('#clear-filters-btn');
  check(30);
  assert.equal(firstBucket(), '2026-12-12 19:00:41');
  assert.equal(window.localStorage.getItem('dblens.auditViewer.timeZone'), 'America/New_York');
  range('5m');
  click('#range-trigger');
  id('range-from').value = 'now-4m';
  click('#zone-trigger');
  click('[data-zone="browser"]');
  check(4);
  assert.equal(id('range-from').value, 'now-4m');
  assert.equal(window.localStorage.getItem('dblens.auditViewer.timeZone'), null);
});

test('DST transitions reject ambiguous local input and preserve explicit UTC instants', t => {
  const lines = ['2026-11-01T05:30:00.001Z', '2026-11-01T06:30:00.001Z'].map((timestamp, i) =>
    JSON.stringify({ ...JSON.parse(events[i]), timestamp }));
  const { id, click, check } = viewer(t, { lines, savedZone: 'America/New_York' });
  click('#tab-btn-statistics');
  const times = id('audit-table-body').querySelectorAll('tr td:first-child span');
  assert.equal(times[0].textContent, times[1].textContent);
  assert.match(times[0].title, /UTC-05:00/);
  assert.match(times[1].title, /UTC-04:00/);
  click('#range-trigger');
  for (const invalid of ['2026-03-08 02:30:00', '2026-11-01 01:15:00']) {
    id('range-from').value = invalid;
    id('range-form').requestSubmit();
    assert.equal(id('range-error').hidden, false);
  }
  id('range-from').value = '2026-11-01T06:30:00Z';
  id('range-form').requestSubmit();
  check(1);
  click('#range-trigger');
  click('#zone-trigger');
  click('[data-zone="UTC"]');
  assert.equal(id('range-from').value, '2026-11-01 06:30:00');
  check(1);
});

test('local calendar seconds include both events; switching to UTC keeps the same range', t => {
  const { window, id, click, check } = viewer(t, { savedZone: 'Invalid/Zone' });
  assert.match(id('zone-label').textContent, /^Browser time/);
  click('#tab-btn-statistics');
  click('#range-trigger');
  click('#zone-trigger');
  click('[data-zone="Asia/Shanghai"]');
  for (const key of ['from', 'to']) {
    click(`[data-calendar="${key}"]`);
    id(`calendar-${key}`).value = '2026-12-20T08:01';
    id(`calendar-${key}`).dispatchEvent(new window.Event('input'));
  }
  id('range-form').requestSubmit();
  check(2);
  click('#range-trigger');
  click('#zone-trigger');
  id('zone-search').value = 'utc';
  id('zone-search').dispatchEvent(new window.Event('input'));
  id('zone-search').dispatchEvent(new window.KeyboardEvent('keydown', { key: 'Enter' }));
  assert.equal(id('zone-label').textContent, 'UTC');
  assert.equal(id('range-from').value, '2026-12-20 00:01:00');
  assert.equal(id('range-to').value, '2026-12-20 00:01:00');
  assert.equal(id('menu-time').hidden, false);
  check(2);
});

const mixed = fs.readFileSync(path.join(__dirname, '../../../internal/audit/testdata/mixed.jsonl'), 'utf8').trim().split('\n');
test('v3 results, keyboard details, persistent version warning and truncation filter', t => {
  const { window, id, click, check } = viewer(t, { lines: mixed });
  click('#tab-btn-statistics');
  check(4);
  const warning = id('version-warning').textContent;
  assert.match(warning, /v1: 1/);
  assert.match(warning, /v2: 1/);
  click('[data-filter-key="truncated"][data-filter-value="True"]');
  check(1);
  const row = id('audit-table-body').rows[0];
  assert.match(row.textContent, /3 KiB/);
  assert.match(row.querySelector('[title*="cell_chars"]').title, /rows/);
  row.dispatchEvent(new window.KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
  assert.equal(id('drawer-size').textContent, '3072 B');
  assert.equal(id('drawer-reasons').textContent, 'rows, cell_chars');
  assert.equal(id('drawer-cell-count').textContent, '1');
  click('#drawer-close-btn');
  click('[data-filter-key="truncated"][data-filter-value="False"]');
  check(1);
  click('#audit-table-body tr');
  assert.equal(id('drawer-cell-count').textContent, '0');
  click('#drawer-close-btn');
  click('[data-filter-key="tool"][data-filter-value="list_tables"]');
  check(0);
  click('#clear-filters-btn');
  check(4);
  assert.equal(id('version-warning').textContent, warning);
});

function queryMetrics(id) {
  return ['size', 'mean-size', 'truncation'].map(key => id('stat-kpi-' + key).textContent);
}

test('query statistics use successful queries across all matching pages', t => {
  const { id, click, window } = viewer(t, { lines: [...mixed, ...events] });
  click('#tab-btn-statistics');
  const all = ['4 KiB', '2 KiB', '50%'];
  assert.deepEqual(queryMetrics(id), all);
  click('#page-next-btn');
  assert.deepEqual(queryMetrics(id), all);
  click('#sort-rows');
  assert.deepEqual(queryMetrics(id), all);
  click('[data-filter-key="truncated"][data-filter-value="True"]');
  assert.deepEqual(queryMetrics(id), ['3 KiB', '3 KiB', '100%']);
  click('[data-filter-key="truncated"][data-filter-value="False"]');
  assert.deepEqual(queryMetrics(id), ['1 KiB', '1 KiB', '0%']);
  id('filter-search').value = 'no match';
  id('filter-search').dispatchEvent(new window.Event('input'));
  assert.deepEqual(queryMetrics(id), ['—', '—', '—']);
  click('#clear-filters-btn');
  assert.deepEqual(queryMetrics(id), all);
  click('[data-filter-key="tool"][data-filter-value="list_tables"]');
  assert.deepEqual(queryMetrics(id), ['—', '—', '—']);
});

for (const limit of [0, 2, 4]) {
  test(`query statistics retain complete baseline with ${limit} embedded events`, t => {
    const { id, click, window } = viewer(t, { lines: mixed, limit });
    click('#tab-btn-statistics');
    const all = ['4 KiB', '2 KiB', '50%'];
    assert.deepEqual(queryMetrics(id), all);
    click('[data-filter-key="tool"][data-filter-value="query"]');
    if (limit < 4) {
      assert.match(window.document.body.textContent, /Partial details: .*filtered statistics use only these events/);
      assert.deepEqual(queryMetrics(id), ['—', '—', '—']);
    } else {
      assert.deepEqual(queryMetrics(id), all);
    }
    click('#clear-filters-btn');
    assert.deepEqual(queryMetrics(id), all);
    assert.match(id('version-warning').textContent, /v1: 1/);
  });
}
