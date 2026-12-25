/*
 * The field outbox: keeps a field officer's action when the phone has no
 * signal, and sends it when the connection returns (the existing web's
 * static/js/field-outbox.js, for the drawers this web saves).
 *
 * Only the field actions below are kept. Anything else sent later (a fund
 * approval, a reschedule) is not obviously what the person meant, so it still
 * says the connection is needed. Nothing here is authoritative: the gateway
 * applies every rule when an action is sent, and one it refuses is kept with
 * its reason until the person discards it.
 *
 * One plain script, because two pages run it: the signed-in shell loads it,
 * and /offline carries a copy inside itself, since a page shown without a
 * connection cannot fetch anything.
 */
(function () {
  'use strict';

  if (window.EdifyFieldOutbox || !window.indexedDB) return;

  // The existing web's own store, so work saved before the change-over is
  // still found on the phone it was saved on.
  var DB_NAME = 'edify-outbox';
  var STORE = 'requests';
  var OWNER_KEY = 'edify_outbox_owner';
  var CHANGED = 'edify-outbox-changed';
  var LABELS = [
    [/^\/my-plan\/[^/]+\/complete(-drawer)?\/?$/, 'Complete activity'],
    [/^\/my-plan\/[^/]+\/accountability\/?$/, 'Accountability'],
    [/^\/activities\/[^/]+\/start(\/action)?\/?$/, 'Start activity'],
    [/^\/activities\/[^/]+\/submit(\/action)?\/?$/, 'Submit for review'],
    [/^\/activities\/[^/]+\/evidence(\/action)?\/?$/, 'Evidence upload'],
    [/^\/activities\/[^/]+\/attendance(\/action)?\/?$/, 'Attendance sheet'],
    [/^\/activities\/[^/]+\/ssa-upload(\/action)?\/?$/, 'SSA form'],
    [/^\/activities\/[^/]+\/salesforce-id(\/action)?\/?$/, 'Salesforce ID'],
    [/^\/partner\/activities\/[^/]+\/start(-action)?\/?$/, 'Start activity'],
    [/^\/partner\/activities\/[^/]+\/submit(-action)?\/?$/, 'Submit for review'],
    [/^\/partner\/activities\/[^/]+\/evidence\/?$/, 'Evidence upload'],
  ];

  function labelOf(path) {
    var bare = String(path).split('?')[0];
    var found = LABELS.filter(function (row) { return row[0].test(bare); })[0];
    return found ? found[1] : '';
  }

  /* -- storage --------------------------------------------------------- */

  function openDb() {
    return new Promise(function (resolve, reject) {
      var request = window.indexedDB.open(DB_NAME, 1);
      request.onupgradeneeded = function () {
        // Keys count up, so getAll() is the order the person did things in.
        request.result.createObjectStore(STORE, { keyPath: 'id', autoIncrement: true });
      };
      request.onsuccess = function () { resolve(request.result); };
      request.onerror = function () { reject(request.error); };
    });
  }

  function withStore(mode, work) {
    return openDb().then(function (db) {
      return new Promise(function (resolve, reject) {
        var tx = db.transaction(STORE, mode);
        var request = work(tx.objectStore(STORE));
        tx.oncomplete = function () { db.close(); resolve(request.result); };
        tx.onerror = tx.onabort = function () { db.close(); reject(tx.error); };
      });
    });
  }

  /* -- whose it is ------------------------------------------------------ */

  // Two officers may share a phone: an action is listed and sent only for
  // the account that saved it. The shell writes who is signed in; the
  // sign-in page forgets it.
  function owner() {
    try { return window.localStorage.getItem(OWNER_KEY) || ''; } catch { return ''; }
  }

  // An action the existing web kept names its owner another way and holds a
  // form this web cannot send: it is shown, to be entered again.
  function isOld(entry) { return !entry.values; }

  function shown(entry) {
    if (isOld(entry)) {
      return Object.assign({}, entry, { status: 'attention', message: 'This was saved before Edify was updated and cannot send itself. Enter it again, then discard this.' });
    }
    return entry;
  }

  function list() {
    var who = owner();
    return withStore('readonly', function (store) { return store.getAll(); }).then(function (all) {
      return all.filter(function (entry) { return isOld(entry) ? who !== '' : entry.owner === who; }).map(shown);
    });
  }

  function changed() { window.dispatchEvent(new CustomEvent(CHANGED)); }

  function keep(entry) {
    return withStore('readwrite', function (store) { return store.put(entry); }).then(changed);
  }

  function discard(id) {
    return withStore('readwrite', function (store) { return store.delete(id); }).then(changed);
  }

  function queue(action) {
    if (!owner() || !labelOf(action.path)) return Promise.reject(new Error('not a field action'));
    return keep({ owner: owner(), path: action.path, label: labelOf(action.path), subject: action.subject || '', createdAt: Date.now(),
      values: action.values, status: 'queued', message: '' }).then(function () {
      if (!('serviceWorker' in navigator) || !('SyncManager' in window)) return;
      navigator.serviceWorker.ready.then(function (registration) { return registration.sync.register(DB_NAME); }).catch(function () { /* coming online and opening a page cover it */ });
    });
  }

  /* -- sending ----------------------------------------------------------- */

  function post(entry) {
    return fetch('/api/outbox', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ owner: entry.owner, path: entry.path, values: entry.values }) });
  }

  // The access token is short-lived and has usually run out by the time the
  // signal is back; the refresh address renews it, or leads to sign-in.
  function renew() {
    return fetch('/auth/refresh?next=/offline', { credentials: 'same-origin' }).then(function (res) { return res.ok && new URL(res.url).pathname === '/offline'; });
  }

  // Answers whether sending should stop: nothing later may go before this.
  function send(entry, tally) {
    return post(entry).then(function (res) {
      if (res.status !== 401) return res;
      return renew().then(function (renewed) { return renewed ? post(entry) : res; });
    }).then(function (res) {
      if (res.ok) {
        tally.sent += 1;
        return discard(entry.id).then(function () { return false; });
      }
      if (res.status !== 422) return true;
      return res.json().catch(function () { return {}; }).then(function (answer) {
        entry.status = 'attention';
        entry.message = String(answer.error || 'This could not be saved.').slice(0, 300);
        return keep(entry);
      }).then(function () { return false; });
    }, function () { return true; });
  }

  var sending = null;

  function sendAll() {
    if (sending) return sending;
    if (!navigator.onLine) return Promise.resolve(0);
    var tally = { sent: 0 };
    var run = function () {
      // Read inside the lock: another tab may have sent these meanwhile.
      return list().then(function (entries) {
        return entries.filter(function (entry) { return entry.status === 'queued'; }).reduce(function (before, entry) {
          return before.then(function (stopped) { return stopped || send(entry, tally); });
        }, Promise.resolve(false));
      });
    };
    sending = (navigator.locks ? navigator.locks.request('edify-field-outbox-send', run) : run())
      .then(function () { return tally.sent; }, function () { return tally.sent; })
      .then(function (sent) { sending = null; return sent; });
    return sending;
  }

  window.EdifyFieldOutbox = Object.freeze({
    CHANGED: CHANGED, OWNER_KEY: OWNER_KEY, takes: function (path) { return labelOf(path) !== ''; },
    list: list, queue: queue, discard: discard, sendAll: sendAll,
  });
})();
