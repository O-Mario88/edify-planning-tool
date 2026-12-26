import { rowAction, tickedForm } from '../ui/page/schoolActions';

const school = { id: 'c1', schoolId: 'JR-0004' };

describe('what a school row opens in the app', () => {
  it('opens each form itself, never the website', () => {
    expect(rowAction('schedule', school)).toEqual({ kind: 'schedule', schoolId: 'JR-0004' });
    expect(rowAction('change_cluster', school)).toEqual({ kind: 'cluster', schoolId: 'c1' });
    expect(rowAction('assign_to_project', school)).toEqual({ kind: 'project', schoolId: 'c1' });
    expect(rowAction('take', school)).toEqual({ kind: 'form', path: '/schools/c1/take' });
    expect(rowAction('reassign_owner', school)).toEqual({ kind: 'form', path: '/schools/JR-0004/transfer-owner' });
  });

  it('opens the school for what is done on its own page', () => {
    expect(rowAction('complete', school)).toEqual({ kind: 'profile', schoolId: 'c1' });
  });

  it('names every ticked school once', () => {
    expect(tickedForm('/schools/bulk-match-staff', ['c1', 'c 2'])).toBe('/schools/bulk-match-staff?school_ids=c1,c%202');
  });
});
