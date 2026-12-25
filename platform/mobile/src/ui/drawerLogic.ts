/**
 * What a web drawer's own script does, for the native drawer: which parts
 * are shown for the choices made, which choices a field offers, what a
 * change clears, and what a save sends. Pure, so it is tested without a
 * device.
 */
import { create } from '@bufbuild/protobuf';

import { DrawerItemSchema, PageDrawerSchema } from '../gen/edify/screens/v1/drawer_pb';
import type { DrawerItem, PageDrawer } from '../gen/edify/screens/v1/drawer_pb';
import type { DrawerCondition, DrawerField, DrawerOption } from '../gen/edify/screens/v1/form_pb';
import type { PageForm } from '../gen/edify/screens/v1/page_pb';

export type Values = Readonly<Record<string, string>>;
/** Choices a field's reload brought, by the field they belong to. */
export type Reloaded = Readonly<Record<string, readonly DrawerOption[]>>;

/** Shown when there is no condition, or any condition's field holds one of its values. */
export function isShown(conditions: readonly DrawerCondition[], values: Values): boolean {
  return (
    conditions.length === 0 ||
    conditions.some((condition) => condition.values.includes(values[condition.field] ?? ''))
  );
}

/** Consecutive fields of the same row belong side by side; every other item is a group of its own, with no row. */
export function inRows(items: readonly DrawerItem[]): { readonly row: string; readonly items: DrawerItem[] }[] {
  const out: { row: string; items: DrawerItem[] }[] = [];
  for (const item of items) {
    const row = item.kind.case === 'field' ? item.kind.value.row : '';
    const last = out[out.length - 1];
    if (row && last?.row === row) {
      last.items.push(item);
    } else {
      out.push({ row, items: [item] });
    }
  }
  return out;
}

export function fieldsOf(drawer: PageDrawer): DrawerField[] {
  return drawer.items.flatMap((item) => (item.kind.case === 'field' ? [item.kind.value] : []));
}

export function initialValues(drawer: PageDrawer): Record<string, string> {
  return Object.fromEntries(fieldsOf(drawer).map((field) => [field.name, field.value]));
}

/** The choices a field offers now: reloaded ones first, and only those that
 * belong to the value of the field it is grouped by (a parish's sub-county).
 * A choice with no group (the "Select ..." line) always stays. */
export function choicesFor(field: DrawerField, values: Values, reloaded: Reloaded): readonly DrawerOption[] {
  const choices = reloaded[field.name] ?? field.options;
  if (!field.groupBy) {
    return choices;
  }
  const owner = values[field.groupBy] ?? '';
  return choices.filter((choice) => !choice.group || choice.group === owner);
}

/** The fields a change to `name` empties: the one it reloads, and every
 * field tied to that one, as the web's script empties them. */
export function clearedBy(drawer: PageDrawer, name: string): string[] {
  const fields = fieldsOf(drawer);
  const cleared: string[] = [];
  const queue = [name];
  while (queue.length > 0) {
    const current = queue.shift() as string;
    const source = fields.find((field) => field.name === current);
    const dependants = fields.filter(
      (field) =>
        (source?.reloadsTarget === field.name || field.groupBy === current) && !cleared.includes(field.name),
    );
    for (const field of dependants) {
      cleared.push(field.name);
      queue.push(field.name);
    }
  }
  return cleared;
}

/** The values once every field that is now hidden is back to how the form
 * opened, as a drawer's script resets a part it hides. */
export function withHiddenReset(drawer: PageDrawer, values: Values): Record<string, string> {
  const next: Record<string, string> = { ...values };
  for (let pass = 0; pass <= drawer.items.length; pass += 1) {
    let isChanged = false;
    for (const item of drawer.items) {
      if (item.kind.case !== 'field') {
        continue;
      }
      const field = item.kind.value;
      if (isShown(item.showWhen, next) && isShown(field.showWhen, next)) {
        continue;
      }
      if ((next[field.name] ?? '') !== field.value) {
        next[field.name] = field.value;
        isChanged = true;
      }
    }
    if (!isChanged) {
      break;
    }
  }
  return next;
}

/** A field whose change draws the whole drawer again (it names no field to reload). */
function redraws(field: DrawerField): boolean {
  return Boolean(field.reloadsPath) && !field.reloadsTarget && ['select', 'radio', 'date', 'checkbox'].includes(field.kind);
}

/** The address a drawer is read from again once `field` changed: its own, carrying every field that shapes the drawer. '' when the change does not. */
export function redrawPath(drawer: PageDrawer, field: DrawerField, values: Values): string {
  if (!redraws(field)) {
    return '';
  }
  const [route = '', query = ''] = field.reloadsPath.split('?');
  const shaping = fieldsOf(drawer).filter(redraws);
  const kept = query.split('&').filter((part) => part && !shaping.some((one) => part.startsWith(`${one.name}=`)));
  const asked = shaping.map((one) => `${one.name}=${encodeURIComponent(values[one.name] ?? '')}`);
  return `${route}?${[...kept, ...asked].join('&')}`;
}

/** The values of a drawer drawn again: as it opens now, with what the person had entered kept wherever it can still be chosen. */
export function redrawnValues(before: PageDrawer, after: PageDrawer, values: Values): Record<string, string> {
  const opened = initialValues(before);
  const next = initialValues(after);
  for (const field of fieldsOf(after)) {
    const { name } = field;
    const typed = values[name];
    if (typed === undefined || typed === (opened[name] ?? '')) {
      continue;
    }
    const offered = field.options.map((choice) => choice.value);
    const isListed = field.kind === 'checklist' ? ticked(typed).every((one) => offered.includes(one)) : offered.includes(typed);
    if (offered.length === 0 || isListed) {
      next[name] = typed;
    }
  }
  return next;
}

/** What a save sends: every shown field's value. A hidden field is not sent,
 * as a browser does not send a field its script has hidden and disabled. */
export function valuesToSend(drawer: PageDrawer, values: Values): Record<string, string> {
  const sent: Record<string, string> = {};
  for (const item of drawer.items) {
    if (item.kind.case !== 'field') {
      continue;
    }
    const field = item.kind.value;
    if (isShown(item.showWhen, values) && isShown(field.showWhen, values)) {
      sent[field.name] = values[field.name] ?? '';
    }
  }
  return sent;
}

/** A checklist's ticked choices, from its value (their values joined by commas). */
export function ticked(value: string): string[] {
  return value.split(',').filter((part) => part !== '');
}

/** A checklist's value once `picked` are ticked (or unticked): the ticked
 * choices in the order the list shows them, any ticked elsewhere kept after. */
export function withTicked(
  value: string,
  choices: readonly DrawerOption[],
  picked: readonly string[],
  isOn: boolean,
): string {
  const current = new Set(ticked(value));
  for (const choice of picked) {
    if (isOn) {
      current.add(choice);
    } else {
      current.delete(choice);
    }
  }
  const order = choices.map((choice) => choice.value);
  const shown = order.filter((choice) => current.has(choice));
  const elsewhere = [...current].filter((choice) => !order.includes(choice));
  return [...shown, ...elsewhere].join(',');
}

/** The first shown, required field left empty — by its label — as the
 * browser stops a save on it; '' when the save may go. */
export function missingField(drawer: PageDrawer, values: Values): string {
  for (const item of drawer.items) {
    if (item.kind.case !== 'field') {
      continue;
    }
    const field = item.kind.value;
    const isAsked = field.required && !field.readOnly && isShown(item.showWhen, values) && isShown(field.showWhen, values);
    if (isAsked && (values[field.name] ?? '').trim() === '') {
      return field.label || field.name;
    }
  }
  return '';
}

/** A form a page shows itself, as a drawer: the same parts, values and stops. */
export function asDrawer(form: PageForm): PageDrawer {
  return create(PageDrawerSchema, {
    title: form.title,
    items: form.items.map((item) => create(DrawerItemSchema, { kind: item.kind, showWhen: item.showWhen })),
    submitLabel: form.submitLabel,
    canSubmit: true,
  });
}
