/**
 * School loan referrals in the app: who finds them under their menu, and the
 * small rules the screens share. The gateway decides what each role may see
 * and do; these only decide where the pages are listed.
 */
import { create } from '@bufbuild/protobuf';

import { home } from '../../config/homeCountry';
import type { NavSection } from '../../gen/edify/screens/v1/navigation_pb';
import { NavItemSchema, NavSectionSchema } from '../../gen/edify/screens/v1/navigation_pb';

export const LOANS_URL = 'loans:referrals';
export const LENDER_CHANNELS_URL = 'loans:lenders';
export const MY_REFERRALS_URL = 'loans:mine';
export const STAFF_LOANS_URL = 'loans:portfolio';
export const SHARE_URL = 'loans:share';
export const LENDER_CASES_URL = 'loans:cases';

/** Edify staff who follow loan referrals (apps/core/rbac.py). Admin is not one. */
const STAFF_ROLES = new Set(['BusinessTransformationOfficer', 'CountryDirector', 'RegionalVicePresident']);
/** Field staff who follow their own schools' loans (staff loan tracking brief). */
const FIELD_ROLES = new Set(['CCEO', 'Program Lead']);
/** A lending partner's own staff. */
const LENDER_ROLES = new Set(['MfiPartnerAdmin', 'MfiLoanOfficer']);

export function isLenderRole(role: string): boolean {
  return LENDER_ROLES.has(role);
}

/** The loans section of the caller's menu, or null when they have none. */
export function loansSection(role: string): NavSection | null {
  const item = (label: string, url: string) => create(NavItemSchema, { label, url, native: true });
  if (STAFF_ROLES.has(role)) {
    return create(NavSectionSchema, {
      label: 'Loans & Financing',
      items: [
        item('Schools & loans', STAFF_LOANS_URL),
        item('Loan referrals', LOANS_URL),
        item('Lending partners', LENDER_CHANNELS_URL),
        item('Share loan application', SHARE_URL),
      ],
    });
  }
  if (FIELD_ROLES.has(role)) {
    return create(NavSectionSchema, {
      label: 'Loans & Financing',
      items: [item("My schools' loans", STAFF_LOANS_URL), item('Share loan application', SHARE_URL)],
    });
  }
  if (LENDER_ROLES.has(role)) {
    return create(NavSectionSchema, {
      label: 'School loans',
      items: [item('Lender cases', LENDER_CASES_URL), item('Referrals to us', MY_REFERRALS_URL), item('Share loan application', SHARE_URL)],
    });
  }
  return null;
}

const LOAN_URLS = new Set([LOANS_URL, LENDER_CHANNELS_URL, MY_REFERRALS_URL, STAFF_LOANS_URL, SHARE_URL, LENDER_CASES_URL]);

export function isLoansUrl(url: string): boolean {
  return LOAN_URLS.has(url);
}

/** An amount in whole units of the country's money, grouped: "UGX 45,000,000". */
export function formatMoney(value: bigint | number): string {
  const digits = BigInt(value).toString();
  const negative = digits.startsWith('-');
  const plain = negative ? digits.slice(1) : digits;
  const grouped = plain.replace(/\B(?=(\d{3})+(?!\d))/g, ',');
  return `${home().currency} ${negative ? '-' : ''}${grouped}`;
}

const GROUPED = /^\d{1,3}(,\d{3})+$/;

/** An amount typed as "38,500,000" or "UGX 1 500 000"; null when unclear. */
export function parseMoney(raw: string): bigint | null {
  let value = raw
    .trim()
    .replace(/^([a-z]{3}(?=[\s\d])|ushs?\.?|k?shs?\.?)\s*/i, '')
    .replace(/\/=$/, '')
    .replace(/\s/g, '');
  if (value === '') {
    return null;
  }
  if (value.includes(',')) {
    if (!GROUPED.test(value)) {
      return null;
    }
    value = value.replace(/,/g, '');
  }
  return /^\d{1,12}$/.test(value) ? BigInt(value) : null;
}

/** The colour family of an application status. */
export function loanStatusTone(status: string): 'good' | 'alert' | 'caution' | 'info' | 'plain' {
  switch (status) {
    case 'approved':
    case 'disbursed':
    case 'closed':
      return 'good';
    case 'declined':
    case 'withdrawn':
      return 'alert';
    case 'information_requested':
    case 'submitted':
      return 'caution';
    default:
      return 'info';
  }
}

/** "2026-11-11T03:45:00Z" or "2026-11-11" as "11 Nov 2026" (empty for none). */
export function shortDate(stamp: string): string {
  if (!stamp) {
    return '';
  }
  const day = new Date(stamp.length === 10 ? `${stamp}T12:00:00Z` : stamp);
  if (Number.isNaN(day.getTime())) {
    return '';
  }
  return day.toLocaleDateString('en-GB', { day: 'numeric', month: 'short', year: 'numeric', timeZone: home().timeZone });
}

/** Today in the country as an ISO date. */
export function todayISO(now: Date = new Date()): string {
  return now.toLocaleDateString('en-CA', { timeZone: home().timeZone });
}
