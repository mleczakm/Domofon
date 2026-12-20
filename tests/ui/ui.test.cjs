const { test } = require('node:test');
const assert = require('node:assert/strict');
const { execFileSync, spawn } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const net = require('node:net');
const path = require('node:path');
const { chromium } = require('playwright');

const repo = path.resolve(__dirname, '../..');
const url = 'http://127.0.0.1:18472';
const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'domofon-ui-'));
const env = { ...process.env, APP_ENV: 'development', DATABASE_PATH: path.join(temp, 'test.db'), ADDR: '127.0.0.1:18472', BASE_URL: url };
for (const key of ['SMTP_HOST', 'SMTP_USER', 'SMTP_PASSWORD', 'TURNSTILE_SITE_KEY', 'TURNSTILE_SECRET_KEY', 'SUPERADMIN_EMAIL', 'SUPERADMIN_NAME']) delete env[key];
async function login(page, email) {
  await page.goto(url + '/logowanie');
  await page.locator('[name=email]').fill(email);
  await page.locator('[name=password]').fill('domofon-dev-haslo');
  await page.locator('button[type=submit]').click();
}
async function noOverflow(page) {
  const size = await page.evaluate(() => [document.documentElement.scrollWidth, document.documentElement.clientWidth]);
  assert.ok(size[0] <= size[1], `overflow: ${size}`);
}
test('syntetyczne dane: responsywność i podstawowe ścieżki', {timeout: 120000}, async () => {
  await new Promise((resolve, reject) => { const probe = net.createServer(); probe.once('error', reject); probe.listen(18472, '127.0.0.1', () => probe.close(resolve)); });
  const binary = path.join(temp, 'domofon');
  execFileSync('go', ['build', '-o', binary, './cmd/domofon'], {cwd: repo, env});
  execFileSync(binary, ['dev-seed'], {cwd: repo, env});
  const server = spawn(binary, ['serve'], {cwd: repo, env, stdio: 'ignore'});
  let browser;
  try {
    for (let i=0; i<100; i++) { try { if (server.exitCode !== null) throw Error('Serwer zakończył pracę'); const r=await fetch(url+'/healthz'); if(r.ok) break; } catch {} await new Promise(r=>setTimeout(r,100)); if(i===99) throw Error('Serwer nie uruchomił się'); }
    browser = await chromium.launch({executablePath: process.env.CHROMIUM_PATH || '/usr/bin/chromium', args:['--no-sandbox']});
    const initial=await browser.newPage(); await login(initial,'jan@example.com');
    const janState=await initial.context().storageState(); await initial.close();
    for (const width of [320,390,768,1280]) {
      const page = await browser.newPage({viewport:{width,height:844}, colorScheme:width===768?'dark':'light', storageState:janState});
      await page.goto(url); await noOverflow(page);
      assert.equal(await page.locator('input[name=_gotcha]').count(),1);
      await page.goto(url+'/slowackiego2/'); await noOverflow(page);
      if(width===390) assert.ok(await page.locator('.issue .title').first().evaluate(e=>e.getBoundingClientRect().top)<422);
      await page.locator('input[name=q]').fill('brama'); await page.getByRole('button',{name:'Szukaj'}).click();
      assert.match(await page.locator('.issue').first().innerText(),/brama/i);
      await page.locator('.issue form button').first().click();
      assert.equal(await page.locator('input[name=q]').inputValue(),'brama');
      await page.locator('.issue .title').first().click();
      assert.match(await page.locator('[data-list-return]').getAttribute('href'),/q=brama/);
      await page.close();
    }
    const prototype=await browser.newPage({viewport:{width:390,height:844}});
    await prototype.goto('file://'+path.join(__dirname,'prototyp-integracji.html'));
    await prototype.getByRole('button',{name:'Sprawdź przykładowy import'}).click();
    assert.match(await prototype.locator('#message').innerText(),/Dodano: 2.*Konflikty: 1/);
    await prototype.getByRole('button',{name:'Ponów próbę'}).click();
    assert.match(await prototype.locator('#message').innerText(),/Dodano: 0.*Konflikty: 1/);
    await prototype.close();
    const keyboard=await browser.newPage({viewport:{width:1280,height:844},colorScheme:'dark',storageState:janState}); await keyboard.goto(url+'/slowackiego2/');
    const menu=keyboard.locator('.account-menu summary'); await menu.focus(); await keyboard.keyboard.press('Enter');
    assert.equal(await keyboard.locator('.account-menu').evaluate(e=>e.open),true);
    await keyboard.keyboard.press('Escape'); assert.equal(await keyboard.locator('.account-menu').evaluate(e=>e.open),false);
    await keyboard.evaluate(()=>document.body.style.zoom='2'); await noOverflow(keyboard); await keyboard.close();
    const admin=await browser.newPage({viewport:{width:320,height:844}});
    await login(admin,'admin@example.com'); await admin.goto(url+'/slowackiego2/admin'); await noOverflow(admin);
    assert.equal(await admin.getByRole('button',{name:'Akceptuj'}).count(),2);
    assert.ok(await admin.getByText('nie ma na liście').isVisible());
    await admin.goto(url+'/slowackiego2/sprawy/4');
    await admin.getByText('Komentarz dla sąsiadów',{exact:true}).last().click();
    assert.equal(await admin.getByRole('button',{name:'Dodaj komentarz'}).count(),1);
    assert.equal(await admin.locator('[data-delay]').isHidden(),true);
    await admin.close();
    const jan = await browser.newPage({storageState:janState});
    const piotr = await browser.newPage();
    await login(piotr, 'piotr@example.com');
    await jan.goto(url+'/slowackiego2/sprawy/3'); assert.ok(await jan.getByRole('heading',{name:/Rozliczenie wody/}).isVisible());
    const privateResponse = await piotr.goto(url+'/slowackiego2/sprawy/3'); assert.equal(privateResponse.status(),404);
    await jan.goto(url+'/slowackiego2/sprawy/4');
    await jan.getByText('Zamknij sprawę',{exact:true}).click();
    assert.ok(await jan.getByText('Zamknięcie sprawy nie anuluje oczekujących wiadomości.',{exact:false}).isVisible());
    assert.ok(await jan.locator('textarea[name=body]').isVisible());
    await jan.getByRole('button',{name:'Potwierdź zamknięcie'}).click();
    assert.equal(await jan.locator('textarea[name=body]').count(),0);
    await jan.goto(url+'/slowackiego2/sprawy/nowa');
    await jan.locator('#title').fill('Prywatna zaplanowana sprawa');
    await jan.locator('#body').fill('Testowa prywatna wiadomość do zarządcy.');
    await jan.locator('#visibility').selectOption('private');
    await jan.locator('#delay').selectOption('24h');
    await jan.getByRole('button',{name:'Zaplanuj wysyłkę'}).click();
    assert.ok(await jan.getByRole('button',{name:'Wyślij teraz'}).isVisible());
    assert.ok(await jan.getByRole('button',{name:'Wycofaj',exact:true}).isVisible());
    assert.equal(await jan.getByRole('button',{name:'Popieram',exact:true}).count(),0);
    assert.ok(await jan.getByText('Prywatną wiadomość możesz wysłać wcześniej albo wycofać.').isVisible());
    await jan.getByRole('button',{name:'Wycofaj',exact:true}).click();
    assert.ok(await jan.getByText('Wycofana, nie wysłano').isVisible());
    await jan.goto(url+'/slowackiego2/sprawy/nowa');
    await jan.locator('#title').fill('Testowa lampa na klatce');
    await jan.locator('#body').fill('Proszę o sprawdzenie testowej lampy na klatce.');
    await jan.locator('#delay').selectOption('24h');
    await jan.getByRole('button',{name:'Zaplanuj wysyłkę'}).click();
    assert.ok(await jan.getByRole('heading',{name:/Testowa lampa na klatce/}).isVisible());
    assert.ok(await jan.getByText('Zaplanowana',{exact:false}).first().isVisible());
    await jan.close(); await piotr.close();
    const live=await browser.newPage({viewport:{width:390,height:844},storageState:janState});
    await live.addInitScript(() => { window.EventSource = class { constructor() { window.fakeStream=this; this.handlers={}; } addEventListener(name, fn) { this.handlers[name]=fn; } emit(name, data) { this.handlers[name]({data:JSON.stringify(data)}); } }; });
    await live.goto(url+'/slowackiego2/sprawy/1');
    const editor=live.locator('textarea[name=body]'); await editor.fill('Niedokończona wiadomość testowa'); await editor.focus();
    await live.evaluate(()=>window.fakeStream.emit('issue',{number:1}));
    assert.equal(await editor.inputValue(),'Niedokończona wiadomość testowa');
    assert.equal(await editor.evaluate(e=>document.activeElement===e),true);
    assert.ok(await live.getByText('W sprawie są nowe zmiany.',{exact:false}).isVisible()); await live.close();
    const pending=await browser.newPage(); await login(pending,'ewa@example.com'); await pending.goto(url+'/slowackiego2/oczekiwanie');
    assert.ok(await pending.getByText('Twoje zgłoszenie czeka na akceptację',{exact:false}).isVisible()); await pending.close();
    const nojs=await browser.newPage({javaScriptEnabled:false,viewport:{width:390,height:844}});
    await login(nojs,'piotr@example.com'); await nojs.goto(url+'/slowackiego2/');
    assert.ok(await nojs.locator('.issue').count()>0); await nojs.close();
  } finally { if(browser) await browser.close(); server.kill(); fs.rmSync(temp,{recursive:true,force:true}); }
});
