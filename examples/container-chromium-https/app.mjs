import { createServer } from 'node:http';
createServer((req, res) => {
  res.setHeader('Content-Type', 'text/plain');
  res.end(req.url === '/value' ? 'canonical request' : 'container Chromium');
}).listen(Number(process.env.PORT), '127.0.0.1');
