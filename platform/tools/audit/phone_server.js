const http=require('http'),fs=require('fs'),path=require('path');// The phone app's web export and the gateway behind one address: node phone_server.js <export folder>
const R=path.resolve(process.argv[2]);
const T={'.js':'text/javascript','.html':'text/html','.ico':'image/x-icon','.ttf':'font/ttf','.png':'image/png','.wasm':'application/wasm','.css':'text/css'};
http.createServer((q,s)=>{const u=decodeURIComponent(q.url.split('?')[0]);const f=path.join(R,u);
 if(q.method==='GET'&&u!=='/'&&f.startsWith(R)&&fs.existsSync(f)&&fs.statSync(f).isFile()){s.writeHead(200,{'content-type':T[path.extname(f)]||'application/octet-stream','cross-origin-embedder-policy':'credentialless','cross-origin-opener-policy':'same-origin'});return fs.createReadStream(f).pipe(s)}
 if(q.method==='GET'&&!u.startsWith('/api')&&!u.startsWith('/edify')&&(q.headers.accept||'').includes('text/html')){s.writeHead(200,{'content-type':'text/html','cross-origin-embedder-policy':'credentialless','cross-origin-opener-policy':'same-origin'});return fs.createReadStream(R+'/index.html').pipe(s)}
 const p=http.request({host:'127.0.0.1',port:8090,path:q.url,method:q.method,headers:q.headers},r=>{s.writeHead(r.statusCode,r.headers);r.pipe(s)});p.on('error',()=>{s.writeHead(502);s.end()});q.pipe(p)}).listen(8099);
