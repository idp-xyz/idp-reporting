// The two published team reports the demo's evidence and its seeding use (S28-C, ADR 0031), made over the public API by two people of the
// demo: the token's person saves a report in the team space, the colleague (REPORTING_DEMO_COLLEAGUE_TOKEN) approves it. One place, so that
// scripts/seed_demo_data.mjs, scripts/ux_baseline_s07.mjs and the browser scripts show and measure the same reports.
export const demoReports = [
  {
    schema_version: '1.0',
    name: '客户应收明细',
    description: '每个客户在一个日期还没有付清的金额，按账龄段小计。',
    folder: '财务',
    binding: {integration_id: 'brant-contract-demo', dataset: {id: 'receivables.aging', version: '1.0.0'}},
    parameters: [
      {id: 'company', label: '公司', required: true, target: {kind: 'companies'}},
      {id: 'as_of', label: '截止日期', required: true, target: {kind: 'as_of'}, default: {relative: 'yesterday'}},
      {
        id: 'bucket',
        label: '账龄段',
        help: '不选就是全部账龄段。',
        target: {kind: 'filter', field: 'aging.bucket', operator: 'in'},
      },
    ],
    fixed: {},
    presentations: [
      {
        kind: 'table',
        table: {
          title: '客户应收明细',
          columns: [
            {id: 'aging.bucket', align: 'left'},
            {id: 'customer.id', align: 'left'},
            {id: 'ar.open_balance', align: 'right', label: '未收金额'},
          ],
          subtotals: {by: 'aging.bucket'},
        },
      },
    ],
    export_formats: ['xlsx'],
  },
  {
    schema_version: '1.0',
    name: '在途运单时效',
    description: '一段时间里揽收的运单：何时签收、在途多少小时。',
    folder: '运营',
    binding: {integration_id: 'transit-contract-demo', dataset: {id: 'shipments.transit', version: '1.0.0'}},
    parameters: [
      {id: 'company', label: '公司', required: true, target: {kind: 'companies'}},
      {
        id: 'picked',
        label: '揽收时间',
        required: true,
        target: {kind: 'filter', field: 'shipment.picked_up_at', operator: 'between'},
        default: {values: ['2026-10-23T16:00:00Z', '2026-10-31T15:59:59Z']},
      },
      {
        id: 'service',
        label: '服务',
        target: {kind: 'filter', field: 'shipment.service_code', operator: 'eq'},
      },
      {
        id: 'hours',
        label: '在途不少于（小时）',
        target: {kind: 'filter', field: 'shipment.transit_hours', operator: 'ge'},
      },
    ],
    fixed: {as_of: {relative: 'yesterday'}},
    sort: [{field: 'shipment.picked_up_at', direction: 'asc'}],
    presentations: [
      {
        kind: 'table',
        table: {
          columns: [
            {id: 'shipment.no', align: 'left'},
            {id: 'shipment.service_code', align: 'left'},
            {id: 'shipment.destination_country', align: 'left'},
            {id: 'shipment.picked_up_at', align: 'left'},
            {id: 'shipment.delivered_at', align: 'left'},
            {id: 'shipment.transit_hours', align: 'right'},
          ],
        },
      },
    ],
    export_formats: ['xlsx'],
  },
];

async function ask(base, token, path, body) {
  const response = await fetch(base + '/api/reporting/v1' + path, {
    method: 'POST',
    headers: {Authorization: 'Bearer ' + token, 'Content-Type': 'application/json'},
    body: JSON.stringify(body),
  });
  if (!response.ok) throw new Error('POST ' + path + ': ' + response.status + ' ' + (await response.text()));
  return response.json();
}

// Saves and publishes each report and answers [{id, name}].
export async function publishDemoReports(base, token, colleagueToken) {
  const published = [];
  for (const config of demoReports) {
    const saved = await ask(base, token, '/team/reports', {id: '', expected_version: 0, config});
    await ask(base, colleagueToken, '/team/reports/' + saved.id + '/release', {
      action: 'publish',
      version: saved.version,
      expected_revision: 0,
    });
    published.push({id: saved.id, name: config.name});
  }
  return published;
}
