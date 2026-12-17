// Run with an independently installed Playwright: PLAYWRIGHT_MODULE=/path/to/playwright node this-file.
const {chromium}=require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const assert=require('node:assert/strict');
(async()=>{
 const browser=await chromium.launch({headless:true,executablePath:process.env.CHROMIUM_PATH,args:['--no-sandbox']});
 const root=process.env.POCKET_QA_URL || 'http://127.0.0.1:18787';
 const password=process.env.POCKET_QA_PASSWORD || 'browser-fixture-password-only';
 const widths=[320,375,390,412,820,1440];
 let checks=0; let sessionCookies;
 for(const width of widths){
  const context=await browser.newContext({viewport:{width,height:900},colorScheme:'dark'});
  if(sessionCookies)await context.addCookies(sessionCookies);
  const page=await context.newPage();const errors=[];
  page.on('pageerror',e=>errors.push(e.message));
  page.on('console',m=>{if(m.type()==='error')errors.push(m.text())});
  if(!sessionCookies){
   await page.goto(root+'/models');assert.equal(new URL(page.url()).pathname,'/login');
   await page.locator('input[name=password]').fill(password);
   await Promise.all([page.waitForURL(root+'/'),page.locator('button[type=submit]').click()]);
   sessionCookies=await context.cookies();
  } else await page.goto(root+'/');
  assert.equal(await page.locator('html').getAttribute('data-theme'),'dark','system preference default');
  for(const theme of ['light','dark']){
   await page.evaluate(theme=>{localStorage.setItem('pocket-console.theme',theme)},theme);
   for(const route of ['/','/models','/apps','/network','/settings']){
    const response=await page.goto(root+route,{waitUntil:'networkidle'});assert.equal(response.status(),200,route);
    assert.equal(await page.locator('html').getAttribute('data-theme'),theme,'persistent theme');
    const dims=await page.evaluate(()=>({viewport:innerWidth,html:document.documentElement.scrollWidth,body:document.body.scrollWidth}));
    assert.ok(dims.html<=width && dims.body<=width,`${width} ${theme} ${route}: overflow ${JSON.stringify(dims)}`);
    if(route==='/models'){
     const search=page.locator('#model-search');await search.fill('unmatched-filter');
     await page.waitForFunction(()=>!document.querySelector('#models-list').textContent.includes('Fixture <script>'));
     await search.fill('Org/');await page.waitForFunction(()=>document.querySelector('#models-list').textContent.includes('Fixture <script>'));
    }
    if(process.env.POCKET_QA_SCREENSHOTS && ['/models','/settings','/apps'].includes(route))await page.screenshot({path:`${process.env.POCKET_QA_SCREENSHOTS}/${width}-${theme}-${route.slice(1)}.png`,fullPage:true});
    checks++;
   }
   await page.goto(root+'/models');await page.getByRole('link',{name:'Review load'}).click();
   assert.match(await page.locator('.exact-id').textContent(),/Org\/A%2FB/);
   const dims=await page.evaluate(()=>document.documentElement.scrollWidth);assert.ok(dims<=width,'confirmation overflow');
   // Visit and cancel only: browser tests never issue model mutations.
   await page.getByRole('link',{name:'Cancel',exact:true}).click();
  }
  await page.goto(root+'/settings');await page.getByRole('button',{name:'Check for updates',exact:true}).click();
  await page.waitForURL(root+'/settings#firmware-heading');
  assert.deepEqual(errors,[],`browser or CSP errors at ${width}`);
  await context.close();
 }
 await browser.close();console.log(JSON.stringify({pages:checks,widths,themes:['light','dark'],overflow:0,cspErrors:0,modelMutations:0}));
})().catch(e=>{console.error(e);process.exit(1)});
