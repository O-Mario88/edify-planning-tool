import { inboxView, isInboxUrl, noticeTarget, whenWritten, writePath } from '../screens/inbox/inboxData';
import { drawerOf, overItsPage } from '../ui/page/pageLinks';
import { isNotDrawn, opensOnWeb } from '../webOnly';

describe('what the app opens itself', () => {
  it('opens every page of the app, menu or not', () => {
    for (const path of ['/projects/p1', '/clusters/c1', '/accounts/partner-invoices/i1', '/messages', '/notifications', '/my-plan/a1', '/schools/s1/edtech', '/settings']) {
      expect([path, opensOnWeb(path)]).toEqual([path, false]);
    }
  });
  it('hands the site’s own addresses and files to the browser', () => {
    for (const path of [
      '/admin/x', '/countries', '/exports/school_directory', '/api/evidence/a1/file', '/edtech/files/f1', '/projects/export',
      '/messages/attachments/a1', '/leave/l1/attachment', '/accounts/partner-invoices/i1/download', '/schools/upload/template',
      '/country-planning-oversight/table-export/staff', '/my-professional-development/certificate/c1', '/work-plan/export.xlsx',
      '/help/export/complete', '/debriefs/weekly-report/pdf',
    ]) {
      expect([path, opensOnWeb(path)]).toEqual([path, true]);
    }
  });
  it('knows a page that is not drawn from a server that is down', () => {
    expect(isNotDrawn({ code: 'unavailable', message: 'This page is not available here yet.' })).toBe(true);
    expect(isNotDrawn({ code: 'unavailable', message: 'The service is restarting.' })).toBe(false);
    expect(isNotDrawn({ code: 'not_found', message: 'This was not found, or it is not yours to view.' })).toBe(false);
  });
});

describe('what a Messages address opens', () => {
  it('opens the list, a conversation, a message’s conversation or a new message', () => {
    expect(inboxView('/messages')).toEqual({ kind: 'list' });
    expect(inboxView('/messages?thread=t1#message-m1')).toEqual({ kind: 'thread', id: 't1' });
    expect(inboxView('/messages/m1/')).toEqual({ kind: 'message', id: 'm1' });
    expect(inboxView('/messages?compose=1')).toEqual({ kind: 'compose' });
  });
  it('gives the country’s time, whatever the phone is set to', () => {
    expect(whenWritten('2026-12-26T15:24:00Z')).toBe('26 Dec 2026, 18:24');
    expect(whenWritten('')).toBe('');
  });
  it('is only the inbox’s own', () => {
    expect(isInboxUrl('/messages?thread=t1')).toBe(true);
    expect(isInboxUrl('/messages/m1')).toBe(true);
    expect(isInboxUrl('/messages/thread/t1/reply')).toBe(false);
  });
  it('names the record a new message is about', () => {
    expect(writePath({ context_type: 'school', context_id: 's 1' })).toBe('/messages/new?context_type=school&context_id=s+1');
  });
});

describe('where a notice leads', () => {
  it('opens a form over the page it belongs to', () => {
    const over = overItsPage('/country-planning-oversight/drawer?kind=followups&focus=f1');
    expect(over.startsWith('/country-planning-oversight#drawer=')).toBe(true);
    expect(drawerOf(over)).toBe('/country-planning-oversight/drawer?kind=followups&focus=f1');
    expect(overItsPage('/training-summary/schools').startsWith('/my-plan#drawer=')).toBe(true);
  });
  it('stays in the app for the app’s own addresses alone', () => {
    expect(noticeTarget('/todos?item=1')).toBe('/todos?item=1');
    expect(noticeTarget('//elsewhere.example')).toBe('');
    expect(noticeTarget('https://elsewhere.example')).toBe('');
  });
});
