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

// The report of S29's acceptance task: every line of a month, on the demo's product of many lines (reporting-demo -lines N), whose results have
// more than a thousand rows. Its rows are ordered by the column its subtotals are of, so that the workbook can have them.
export const largeReport = {
  schema_version: '1.0',
  name: '运单收费明细',
  description: '每一行收费：下单日期、服务、目的国、件数、重量和运费，按日期小计。',
  folder: '财务',
  binding: {integration_id: 'lines-contract-demo', dataset: {id: 'shipments.lines', version: '1.0.0'}},
  parameters: [
    {id: 'company', label: '公司', required: true, target: {kind: 'companies'}},
    {
      id: 'service',
      label: '服务',
      help: '不选就是全部服务。',
      target: {kind: 'filter', field: 'line.service_code', operator: 'in'},
    },
  ],
  fixed: {as_of: {relative: 'yesterday'}},
  sort: [
    {field: 'line.booked_on', direction: 'asc'},
    {field: 'line.no', direction: 'asc'},
  ],
  presentations: [
    {
      kind: 'table',
      table: {
        columns: [
          {id: 'line.booked_on', align: 'left'},
          {id: 'line.no', align: 'left'},
          {id: 'line.service_code', align: 'left'},
          {id: 'line.destination_country', align: 'left'},
          {id: 'line.pieces', align: 'right'},
          {id: 'line.weight_kg', align: 'right'},
          {id: 'line.charge', align: 'right'},
        ],
        subtotals: {by: 'line.booked_on'},
      },
    },
  ],
  export_formats: ['xlsx', 'pdf'],
};

// The report of S30's acceptance task (M5, ADR 0036): the same lines added up by service and country, above the lines themselves.
export const summaryReport = {
  ...largeReport,
  name: '运单收费汇总',
  description: '按服务和目的国加总的件数、重量和运费，下面是每一行收费。',
  presentations: [
    {
      kind: 'summary',
      label: '按服务与目的国',
      summary: {
        rows: [{field: 'line.service_code'}, {field: 'line.destination_country'}],
        metrics: [{id: 'line.charge'}, {id: 'line.pieces'}],
        count: '行数',
      },
    },
    {
      kind: 'summary',
      label: '每天各服务的运费',
      summary: {
        rows: [{field: 'line.booked_on', by: 'day'}],
        across: {field: 'line.service_code'},
        metrics: [{id: 'line.charge'}],
        chart: 'line',
      },
    },
    {
      kind: 'summary',
      label: '运费最高的目的国',
      summary: {
        rows: [{field: 'line.destination_country'}],
        metrics: [{id: 'line.charge'}, {id: 'line.weight_kg'}],
        order: {by: 'metric', metric: 0, direction: 'desc'},
        top: 5,
        chart: 'bar',
        footnote: '其余目的国合为一行。',
      },
    },
    ...largeReport.presentations,
  ],
};

// The report of S32's acceptance task: the lines of one service and one country, each with a label that may be printed (ADR 0034). The label's
// template is saved in the team space before the report that names it.
const labelText = (id, source, value, x, y, width, font_size) => ({
  id,
  type: 'text',
  source,
  text: source === 'literal' ? value : '',
  field: source === 'field' ? value : '',
  wrap: false,
  x,
  y,
  width,
  height: 9,
  font_size,
  align: 'left',
  bold: false,
});
export const labelTemplate = {
  schema_version: '2.1',
  kind: 'document',
  binding: {integration_id: 'lines-contract-demo', dataset: {id: 'shipments.lines', version: '1.0.0'}},
  page: {preset: 'label_100x100'},
  group: {fields: ['line.no']},
  bands: {
    page_header: {
      height: 80,
      elements: [
        labelText('e1', 'field', 'line.no', 0, 0, 92, 16),
        {
          id: 'e2',
          type: 'barcode',
          source: 'field',
          text: '',
          field: 'line.no',
          x: 6,
          y: 14,
          width: 80,
          height: 22,
          symbology: 'code128',
          human_readable: false,
        },
        labelText('e3', 'literal', '服务', 0, 42, 20, 10),
        labelText('e4', 'field', 'line.service_code', 22, 42, 70, 12),
        labelText('e5', 'literal', '目的国', 0, 53, 20, 10),
        labelText('e6', 'field', 'line.destination_country', 22, 53, 70, 12),
        labelText('e7', 'literal', '件数', 0, 64, 20, 10),
        labelText('e8', 'field', 'line.pieces', 22, 64, 20, 12),
        labelText('e9', 'field', 'line.weight_kg', 46, 64, 46, 12),
      ],
    },
  },
};
export const labelReport = template => ({
  schema_version: '1.0',
  name: '待发标签',
  description: '一个服务、一个目的国待发的明细，每一行打印一张标签。',
  folder: '仓库',
  binding: {integration_id: 'lines-contract-demo', dataset: {id: 'shipments.lines', version: '1.0.0'}},
  parameters: [
    {id: 'company', label: '公司', required: true, target: {kind: 'companies'}},
    {
      id: 'service',
      label: '服务',
      required: true,
      target: {kind: 'filter', field: 'line.service_code', operator: 'eq'},
    },
    {
      id: 'country',
      label: '目的国',
      required: true,
      target: {kind: 'filter', field: 'line.destination_country', operator: 'eq'},
    },
  ],
  fixed: {as_of: {relative: 'yesterday'}},
  sort: [
    {field: 'line.booked_on', direction: 'asc'},
    {field: 'line.no', direction: 'asc'},
  ],
  presentations: [
    {
      kind: 'table',
      table: {
        columns: [
          {id: 'line.booked_on', align: 'left'},
          {id: 'line.no', align: 'left'},
          {id: 'line.pieces', align: 'right'},
          {id: 'line.weight_kg', align: 'right'},
        ],
      },
    },
    {kind: 'document', label: '标签', template, print: true},
  ],
  export_formats: ['xlsx'],
});

async function ask(base, token, path, body) {
  const response = await fetch(base + '/api/reporting/v1' + path, {
    method: 'POST',
    headers: {Authorization: 'Bearer ' + token, 'Content-Type': 'application/json'},
    body: JSON.stringify(body),
  });
  if (!response.ok) throw new Error('POST ' + path + ': ' + response.status + ' ' + (await response.text()));
  return response.json();
}

// Saves the label's template in the team space and publishes the report that prints it.
export async function publishLabelReport(base, token, colleagueToken) {
  const saved = await ask(base, token, '/team/document-templates', {
    id: '',
    expected_version: 0,
    config: labelTemplate,
  });
  const [report] = await publishDemoReports(base, token, colleagueToken, [
    labelReport({id: saved.id, version: saved.version}),
  ]);
  return report;
}

// Saves and publishes each report and answers [{id, name}].
export async function publishDemoReports(base, token, colleagueToken, reports = demoReports) {
  const published = [];
  for (const config of reports) {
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

// S24-C: a statement for each customer of the receivables, designed in the team space by one person and published by another: what the issue page
// issues many of at once.
export async function publishStatementTemplate(base, token, colleagueToken) {
  const post = async (path, body, as) => {
    const r = await fetch(base + '/api/reporting/v1/team/document-templates' + path, {
      method: 'POST',
      headers: {Authorization: 'Bearer ' + as, 'Content-Type': 'application/json'},
      body: JSON.stringify(body),
    });
    if (!r.ok) throw new Error('the statement template: ' + r.status + ' ' + (await r.text()).slice(0, 200));
    return r.json();
  };
  const name = '客户对账单',
    line = {type: 'text', text: '', wrap: false, height: 8, align: 'left', bold: false, x: 0, width: 120};
  const config = {
    schema_version: '2.0',
    kind: 'document',
    name,
    binding: {integration_id: 'brant-contract-demo', dataset: {id: 'receivables.aging', version: '1.0.0'}},
    group: {fields: ['customer.id']},
    bands: {
      page_header: {
        height: 20,
        elements: [
          {...line, id: 'e1', source: 'literal', text: name, field: '', y: 0, font_size: 14},
          {...line, id: 'e2', source: 'field', field: 'customer.id', y: 10, font_size: 10},
        ],
      },
      detail: {
        elements: [
          {
            id: 'e3',
            type: 'table',
            x: 0,
            width: 190,
            font_size: 9,
            columns: [
              {field: 'aging.bucket', width: 100},
              {field: 'ar.open_balance', width: 90},
            ],
          },
        ],
      },
    },
  };
  const saved = await post('', {id: '', expected_version: 0, config}, token);
  await post('/' + saved.id + '/release', {action: 'publish', version: 1, expected_revision: 0}, colleagueToken);
  return {id: saved.id, name};
}
