// SEED_GPS_UNITS of packages/db/src/seed/gps-units.ts, with the equipment models of the default profile (bka).
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import type { Ctx } from '../export.ts';

const old = (file: string): Promise<Record<string, any>> =>
  import(pathToFileURL(join(process.env.OLD_REPO as string, file)).href);
const IMEI = '860000000000001';

export async function build(ctx: Ctx): Promise<void> {
  const { parseGpsUnits } = await old('packages/db/src/seed/gps-units.ts');
  const { masterFiles } = await old('packages/shared/src/master.ts');
  const models = masterFiles.equipmentModels();
  const gps = (name: string, value: string) =>
    ctx.case('parseGpsUnits', name, { value, site: 'bka' }, () => parseGpsUnits(value, 'bka', models));
  gps('units of this site only', `bka:b 1234 tes:${IMEI}, mbma:DTS 999:860000000000002, bka:DT-999:860000000000003:HD785-7`);
  gps('empty', '');
  gps('commas', ' , ');
  gps('spaces in an entry', ` bka : B 1 : ${IMEI} : HD785-7 `);
  gps('fifth part ignored', `bka:B 1:${IMEI}:HD785-7:x`);
  gps('empty model', `bka:B 1:${IMEI}:`);
  gps('no site', 'B 1234 TES');
  gps('unit code without a space', `bka:B1234TES:${IMEI}`);
  gps('mistake for another site', 'mbma:B 1234 TES:123');
  gps('unknown model', `bka:B 1234 TES:${IMEI}:TIDAK-ADA`);
}
