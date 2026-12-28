// Stands in for the front door on the test copy: made-up totals for Kenya and
// Rwanda, and an Ethiopia that has sent nothing. Test data only.
import http from 'node:http';
const now = () => new Date().toISOString().slice(0, 19) + 'Z';
const K = {schools:1200,core:60,client:1100,champion:40,visited:400,withVisit:860,schoolsUnplanned:300,trained:300,clustered:1100,assessed:800,compared:500,improved:300,declined:50,ssaSum:480000,ssaBefore:250000,ssaNow:280000,coreSet:60,coreComplete:5,coreOnPace:48,attention:333,expected:900,scheduled:1100,due:400,done:150,dueDone:100,onTime:90,verified:60,owed:30,overdue:300,visits:1500,visitsDone:120,trainings:60,trainingsDone:20,visitsRequired:2400,visitsCovered:2000,priorityTenths:500};
const R = {schools:700,core:20,client:680,withVisit:700,assessed:650,compared:400,improved:320,declined:20,ssaSum:400000,ssaBefore:220000,ssaNow:260000,coreSet:20,coreOnPace:19,attention:11,expected:100,scheduled:600,due:100,done:97,dueDone:95,onTime:90,visits:700,visitsDone:90,visitsRequired:1400,visitsCovered:1400};
const c = (code, name, p) => ({code, name, state: 'live', ...(p && {day: now(), received: now(), figures: {currency: '', fy: '2027', schools: p.schools, program: p}})});
http.createServer((q, a) => {
  q.resume().on('end', () => {
    const out = q.method !== 'GET' ? {ok: true, refused: []} : q.url.endsWith('/totals') ? {countries: [c('ET', 'Ethiopia'), c('KE', 'Kenya', K), c('RW', 'Rwanda', R), c('UG', 'Uganda')]} : {parcels: [], receipts: [], countries: []};
    a.setHeader('Content-Type', 'application/json'); a.end(JSON.stringify(out));
  });
}).listen(8195, '127.0.0.1');
