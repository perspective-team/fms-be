// fleetIssueText of A:lib/fleet-setting.ts: the message of each validateFleetDraft issue, in both languages, with and
// without the front name, a reference and unit lists of 0, 1 and 2 codes. apps/web/src/lib is loaded from the old
// working tree (run.sh guards it and sets the app's tsconfig, like the i18n-data module).
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import type { Ctx } from '../export.ts';

type Mod = Record<string, unknown>;

const CODES: [string, string][] = [
  ['name', 'name_required'],
  ['name', 'name_taken'],
  ['front', 'front_required'],
  ['front', 'front_in_use'],
  ['front', 'front_inactive'],
  ['front', 'load_area_no_node'],
  ['material', 'material_required'],
  ['material', 'material_inactive'],
  ['dump', 'dump_required'],
  ['dump', 'dump_inactive'],
  ['dump', 'dump_no_node'],
  ['dump', 'dump_material_mismatch'],
  ['dump', 'dump_same_as_load'],
  ['trucks', 'truck_model_incompatible'],
  ['trucks', 'truck_no_payload'],
  ['trucks', 'truck_unavailable'],
  ['trucks', 'trucks_need_active'],
  ['trucks', 'too_many_trucks'],
];

export async function build(ctx: Ctx): Promise<void> {
  const old = process.env.OLD_REPO as string;
  const imp = (p: string): Promise<Mod> => import(pathToFileURL(join(old, p)).href) as Promise<Mod>;
  const i18n = (await imp('apps/web/src/lib/i18n/index.ts')) as { setActiveLocale: (l: 'id' | 'en') => void };
  const setting = (await imp('apps/web/src/lib/fleet-setting.ts')) as {
    fleetIssueText: (i: unknown, names: { front?: string | null }) => string;
  };
  for (const locale of ['id', 'en'] as const)
    for (const [field, code] of CODES)
      for (const front of [null, 'Area Front EX-05'])
        for (const [ref, unitIds] of [
          [undefined, undefined],
          ['Fleet EX-02', []],
          ['OB', ['DT-101']],
          ['GF-DZ-ROM', ['DT-101', 'DT-305']],
        ] as [string | undefined, string[] | undefined][]) {
          const issue: Record<string, unknown> = { field, code };
          if (ref !== undefined) issue.ref = ref;
          if (unitIds !== undefined) issue.unitIds = unitIds;
          const name = `${locale} ${code} front=${front} ref=${ref ?? '-'} units=${unitIds?.length ?? '-'}`;
          ctx.case('fleetIssueText', name, { locale, issue, front }, () => {
            i18n.setActiveLocale(locale);
            return setting.fleetIssueText(issue, { front });
          });
        }
}
