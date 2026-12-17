/* Pocket Console — front-end behaviour.
 *
 * Everything in this file is progressive enhancement. The pages are complete
 * and navigable without JavaScript: the theme falls back to the operating
 * system preference, the navigation stays a plain list of links and the
 * model filter falls back to a normal GET form submit.
 *
 * The script adds three things:
 *   1. the theme toggle, stored in localStorage and mirrored in a cookie so a
 *      no-JavaScript form submit and the script agree on the preference;
 *   2. the small-screen navigation drawer;
 *   3. the HTMX configuration, with evaluation disabled and the indicator
 *      styles left to the stylesheet, so the strict content security policy
 *      needs no 'unsafe-eval' and no 'unsafe-inline'.
 */
(function () {
  "use strict";

  var THEME_KEY = "pocket-console.theme";
  var THEME_COOKIE = "pc-theme";
  var THEMES = ["system", "light", "dark"];

  var root = document.documentElement;
  document.getElementById('layout-choice')?.addEventListener('click', function () {
    var useDesktop = !root.hasAttribute('data-tiinyos');
    root.toggleAttribute('data-tiinyos', useDesktop);
    if (useDesktop && root.hasAttribute('data-desktop-enabled')) location.assign('/desktop/');
    try { localStorage.setItem('pc-layout', useDesktop ? 'desktop' : 'classic'); } catch (e) {}
  });

  /* ------------------------------------------------------------- theme */

  function readCookie(name) {
    var parts = document.cookie ? document.cookie.split(";") : [];
    for (var i = 0; i < parts.length; i++) {
      var part = parts[i].trim();
      if (part.indexOf(name + "=") === 0) {
        return decodeURIComponent(part.slice(name.length + 1));
      }
    }
    return null;
  }

  function storedPreference() {
    var value = null;
    try {
      value = window.localStorage.getItem(THEME_KEY);
    } catch (err) {
      value = null;
    }
    if (THEMES.indexOf(value) === -1) {
      value = readCookie(THEME_COOKIE);
    }
    if (THEMES.indexOf(value) === -1) {
      value = "system";
    }
    return value;
  }

  function systemTheme() {
    if (!window.matchMedia) {
      return "light";
    }
    return window.matchMedia("(prefers-color-scheme: dark)").matches
      ? "dark"
      : "light";
  }

  function effectiveTheme(preference) {
    if (preference === "light" || preference === "dark") {
      return preference;
    }
    return systemTheme();
  }

  function persistPreference(preference) {
    try {
      window.localStorage.setItem(THEME_KEY, preference);
    } catch (err) {
      /* Storage can be disabled; the cookie still carries the choice. */
    }
    document.cookie =
      THEME_COOKIE +
      "=" +
      encodeURIComponent(preference) +
      "; path=/; max-age=31536000; samesite=lax";
  }

  function updateToggle(preference) {
    var toggle = document.getElementById("theme-toggle");
    if (!toggle) {
      return;
    }
    var next = effectiveTheme(preference) === "dark" ? "light" : "dark";
    var text = "Switch to " + next + " theme";
    var label = toggle.querySelector("[data-theme-label]");
    if (label) {
      label.textContent = text;
    }
    toggle.setAttribute("aria-label", text);
    toggle.setAttribute("title", text);
  }

  function syncChoices(preference) {
    var choices = document.querySelectorAll(".theme-choice");
    for (var i = 0; i < choices.length; i++) {
      var choice = choices[i];
      var input = choice.querySelector("input");
      if (!input) {
        continue;
      }
      input.checked = input.value === preference;
      if (choice.classList) {
        choice.classList.toggle("is-selected", input.checked);
      }
    }
  }

  function applyTheme(preference) {
    root.setAttribute("data-theme-pref", preference);
    root.setAttribute("data-theme", effectiveTheme(preference));
    updateToggle(preference);
    syncChoices(preference);
  }

  function setPreference(preference) {
    persistPreference(preference);
    applyTheme(preference);
  }

  var toggle = document.getElementById("theme-toggle");
  if (toggle) {
    toggle.addEventListener("click", function () {
      var preference = storedPreference();
      var current = effectiveTheme(preference);
      setPreference(current === "dark" ? "light" : "dark");
    });
  }

  document.addEventListener("change", function(event) {
    var input=event.target;
    if(input.matches('.theme-choice input') && input.checked && THEMES.indexOf(input.value)!==-1) setPreference(input.value);
  });
  document.addEventListener("submit",function(event){if(event.target.matches('form[data-no-submit]')) event.preventDefault();});

  if (window.matchMedia) {
    var media = window.matchMedia("(prefers-color-scheme: dark)");
    var onSystemChange = function () {
      if (storedPreference() === "system") {
        applyTheme("system");
      }
    };
    if (media.addEventListener) {
      media.addEventListener("change", onSystemChange);
    } else if (media.addListener) {
      media.addListener(onSystemChange);
    }
  }

  /* --------------------------------------------------------- navigation */

  var navToggle = document.querySelector(".nav-toggle");
  var sidebar = document.getElementById("sidebar");
  var scrim = document.querySelector("[data-scrim]");

  function isWide() {
    if (!window.matchMedia) {
      return true;
    }
    return window.matchMedia("(min-width: 901px)").matches;
  }

  function setNavOpen(open, moveFocus) {
    if (!sidebar) {
      return;
    }
    if (document.body.classList) {
      document.body.classList.toggle("nav-open", open);
    }
    if (navToggle) {
      navToggle.setAttribute("aria-expanded", open ? "true" : "false");
    }
    if (scrim) {
      scrim.hidden = !open;
    }
    if (!moveFocus) {
      return;
    }
    if (open) {
      var first = sidebar.querySelector("a");
      if (first && first.focus) {
        first.focus();
      }
    } else if (navToggle && navToggle.focus) {
      navToggle.focus();
    }
  }

  if (navToggle) {
    navToggle.addEventListener("click", function () {
      var open = document.body.classList.contains("nav-open");
      setNavOpen(!open, true);
    });
  }

  if (scrim) {
    scrim.addEventListener("click", function () {
      setNavOpen(false, true);
    });
  }

  if (sidebar) {
    sidebar.addEventListener("click", function (event) {
      if (event.target && event.target.closest && event.target.closest("a")) {
        setNavOpen(false, false);
      }
    });
  }

  document.addEventListener("keydown", function (event) {
    if (event.key === "Escape" && document.body.classList.contains("nav-open")) {
      setNavOpen(false, true);
    }
  });

  window.addEventListener("resize", function () {
    if (isWide()) {
      setNavOpen(false, false);
    }
  });

  /* ---------------------------------------------------- device disclosure */

  // The device information is secondary on a phone. The markup ships it open,
  // which is what a wide screen wants, so a narrow screen starts with the
  // disclosure closed and lets the reader open it. Without JavaScript the
  // panel simply stays open, which is longer but still complete.
  var devicePanel = document.getElementById("device-panel");
  if (devicePanel && window.matchMedia && !window.matchMedia("(min-width: 1000px)").matches) {
    devicePanel.removeAttribute("open");
  }

  /* ------------------------------------------------------------- forms */

  var forms = document.querySelectorAll("form[data-no-submit]");
  for (var f = 0; f < forms.length; f++) {
    forms[f].addEventListener("submit", function (event) {
      event.preventDefault();
    });
  }

  /* -------------------------------------------------------------- htmx */

  function configureHtmx() {
    if (!window.htmx) {
      return;
    }
    // No inline script or expression evaluation is needed, which keeps the
    // content security policy free of 'unsafe-eval'.
    window.htmx.config.allowEval = false;
    window.htmx.config.allowScriptTags = false;
    // The page also carries an htmx-config meta element, which is applied
    // before the library starts. Repeating the setting here covers the case
    // where the meta element is missing or the library is loaded later.
    // The indicator styles come from the stylesheet, so the library never
    // injects an inline <style> element the policy would have to allow.
    window.htmx.config.includeIndicatorStyles = false;
  }

  var modelDetailsState = null;
  document.body.addEventListener("htmx:beforeSwap",function(event){
    if (!event.detail.target || event.detail.target.id!=="model-controls") return;
    modelDetailsState={open:{},focus:null};
    event.detail.target.querySelectorAll("details[id],details[data-model-id]").forEach(function(node){modelDetailsState.open[node.id || node.dataset.modelId]=node.open});
    var active=document.activeElement;if(active && event.detail.target.contains(active)) modelDetailsState.focus=active.getAttribute("href");
  });
  document.body.addEventListener("htmx:afterSwap",function(event){
    if (!modelDetailsState || !event.detail.target || event.detail.target.id!=="model-controls") return;
    var saved=modelDetailsState;modelDetailsState=null;
    var current=document.getElementById("model-controls");if(!current)return;
    current.querySelectorAll("details[id],details[data-model-id]").forEach(function(node){if(Object.prototype.hasOwnProperty.call(saved.open,node.id || node.dataset.modelId))node.open=saved.open[node.id || node.dataset.modelId]});
    if(saved.focus){var link=Array.from(current.querySelectorAll("a[href]")).find(function(a){return a.getAttribute("href")===saved.focus});if(link)link.focus({preventScroll:true})}
  });

  configureHtmx();
  document.body.addEventListener("htmx:load", configureHtmx);

  var firmwareTimer = null;
  function watchFirmware() {
    clearTimeout(firmwareTimer);
    var panel = document.getElementById("firmware-monitor");
    if (!panel || panel.dataset.watch !== "true") return;
    var deadline = Date.now()+7200000;
    async function poll() {
      if (!panel.isConnected || document.hidden || Date.now()>deadline) return;
      try {
        var response = await fetch("/firmware/status",{cache:"no-store",credentials:"same-origin"});
        if (!response.ok || response.redirected) throw new Error("offline");
        var status = await response.json();
        var text = panel.querySelector("#firmware-progress");
        text.textContent = status.State + " · " + Math.round(status.Progress) + "% · " + (status.Step || status.Message || "");
        if (status.State !== panel.dataset.state || (!status.Active && !status.Pending)) {navigate(location.href,false);return;}
      } catch(err) {
        panel.querySelector("#firmware-progress").textContent = "Console connection interrupted. The native updater can continue on the device. Keep power connected, then use Reconnect / unlock device below.";
      }
      firmwareTimer=setTimeout(poll,5000);
    }
    firmwareTimer=setTimeout(poll,3000);
  }

  /* Keep navigation and ordinary forms in one document. Only short-lived,
     read-only primary-page responses may be prefetched; never credentials,
     confirmation tickets, speech inputs or administration forms. */
  var navigation = null, mutation = false, admissionPending = false, displayedURL = location.href;
  var screens = ["/", "/models", "/models/imports", "/models/benchmarks", "/apps", "/network", "/settings", "/settings/access", "/settings/account", "/network/wifi", "/apps/manage"];
  var primary = ["/", "/models", "/apps", "/network", "/settings"];
  var preloads = new Map(), screenState = new Map();
  var status = document.getElementById("navigation-status");
  function notify(text) { status.textContent = text; }
  function clearPreloads() { preloads.forEach(function(p){p.controller.abort();});preloads.clear(); }
  async function readPage(url, signal) {
    var r = await fetch(url, {credentials:"same-origin",cache:"no-store",signal:signal});
    return {text:await r.text(),url:r.url,ok:r.ok,redirected:r.redirected};
  }
  function prefetch(link) {
    if (document.hidden || mutation || !link) return;
    var url = new URL(link.href);
    if (url.origin!==location.origin || primary.indexOf(url.pathname)===-1 || url.search || url.hash || url.href===location.href) return;
    var old=preloads.get(url.href);
    if(old && Date.now()-old.started<2000)return;
    if(old)old.controller.abort();
    if(preloads.size>=5){var key=preloads.keys().next().value;preloads.get(key).controller.abort();preloads.delete(key);}
    var controller=new AbortController(),entry={started:Date.now(),controller:controller};
    entry.promise=readPage(url.href,controller.signal).then(function(page){return page.ok&&!page.redirected&&page.text.length<=1048576?page:null;}).catch(function(){return null;});
    preloads.set(url.href,entry);
  }
  function rememberScreen() {
    var main=document.querySelector('#main'),details={};
    main.querySelectorAll('details[id],details[data-model-id]').forEach(function(d){details[d.id||d.dataset.modelId]=d.open;});
    var shown=new URL(displayedURL);screenState.set(shown.pathname+shown.search,{details:details,scroll:scrollY});
    if(screenState.size>20)screenState.delete(screenState.keys().next().value);
  }
  function prepareScreen() {
    document.dispatchEvent(new Event("pocket:screen"));
    watchFirmware();
    applyTheme(storedPreference());
    document.querySelectorAll("[data-webui-link]").forEach(function(link) {
      var url = new URL(location.href); url.port = location.protocol === "https:" ? "8443" : "8080"; url.pathname = "/"; url.search = ""; url.hash = "";
      link.href = url.href;
    });
    document.querySelectorAll('[data-audio-link]').forEach(function(link){var url=new URL(location.href);url.protocol='https:';url.port='8444';url.pathname='/';url.search='';url.hash='';link.href=url.href;});
    document.querySelectorAll(".nav-link").forEach(function(link) {
      var sectionPath = new URL(link.href).pathname;
      if (sectionPath === location.pathname || (sectionPath !== "/" && location.pathname.indexOf(sectionPath + "/") === 0)) link.setAttribute("aria-current", "page"); else link.removeAttribute("aria-current");
      link.classList.remove('is-pending');
    });
  }
  function showPage(page, url, push, preserveScroll) {
    var html=new DOMParser().parseFromString(page.text,'text/html'),main=html.querySelector('#main');
    if(!main || (page.redirected && screens.indexOf(new URL(page.url).pathname)===-1)){clearPreloads();location.assign(page.url||url);return false;}
    var oldMain=document.querySelector('#main');
    document.dispatchEvent(new Event('pocket:leave'));
    oldMain.querySelectorAll('audio,video').forEach(function(a){a.pause();a.removeAttribute('src');a.load();});
    // HTMX's own removal path cancels timers and listeners on detached trees.
    // Plain replaceWith bypasses that cleanup and retains polling subtrees.
    if(window.htmx)window.htmx.remove(oldMain);else oldMain.remove();
    document.querySelector('.app-footer').before(main);
    document.title=html.title;
    var title=html.querySelector('.app-title');if(title)document.querySelector('.app-title').textContent=title.textContent;
    if(push && url!==location.href)history.pushState({},'',url);displayedURL=url;
    if(window.htmx)window.htmx.process(main);
    var saved=screenState.get(new URL(url).pathname+new URL(url).search);
    if(saved)main.querySelectorAll('details[id],details[data-model-id]').forEach(function(d){var key=d.id||d.dataset.modelId;if(Object.prototype.hasOwnProperty.call(saved.details,key))d.open=saved.details[key];});
    prepareScreen();setNavOpen(false,false);
    var anchor=new URL(url).hash,destination=anchor?document.getElementById(decodeURIComponent(anchor.slice(1))):null;
    if(destination)destination.scrollIntoView({block:'start'});else if(preserveScroll)scrollTo(0,saved?saved.scroll:0);else scrollTo(0,0);
    main.focus({preventScroll:true});return true;
  }
  async function navigate(url, push, preserveScroll) {
    rememberScreen();
    if(navigation)navigation.abort();
    var request=new AbortController();navigation=request;
    document.querySelector('#main').setAttribute('aria-busy','true');document.body.classList.add('is-navigating');
    var path=new URL(url).pathname,label=path==='/'?'Overview':path.split('/').filter(Boolean).pop();
    notify('Loading '+label+'…');
    document.querySelectorAll('.nav-link').forEach(function(a){a.classList.toggle('is-pending',new URL(a.href).pathname===path);});
    try {
      var preload=preloads.get(url);preloads.delete(url);
      var page=preload&&Date.now()-preload.started<2000?await preload.promise:null;
      if(preload&&!page)preload.controller.abort();
      if(request!==navigation)return;
      if(!page)page=await readPage(url,request.signal);
      if(request!==navigation)return;
      showPage(page,url,push,preserveScroll);notify('');
    } catch(err) {
      if(err.name!=='AbortError')notify('Could not load this screen. Check the connection and try the link again.');
    } finally {
      if(request===navigation){navigation=null;document.body.classList.remove('is-navigating');document.querySelector('#main').removeAttribute('aria-busy');document.querySelectorAll('.is-pending').forEach(function(a){a.classList.remove('is-pending');});}
    }
  }
  async function submitForm(form, values) {
    if(mutation)return;
    mutation=true;clearPreloads();rememberScreen();
    var startURL=location.href,buttons=Array.from(form.querySelectorAll('button[type=submit]'));
    buttons.forEach(function(b){b.disabled=true;});notify('Working…');
    // Never retry a POST, including after disconnect, timeout or app switching.
    try {
      var r=await fetch(new URL(form.getAttribute('action'),location.href),{method:'POST',credentials:'same-origin',cache:'no-store',body:values||new URLSearchParams(new FormData(form))});
      var text=await r.text();
      if(location.href!==startURL){notify('Request finished. Open its status page to check the result.');return;}
      if(!(r.headers.get('Content-Type')||'').includes('text/html'))throw Error(text.slice(0,400)||'Request could not be verified.');
      var dest=r.redirected?r.url:location.href;
      var dialog=document.getElementById('operation-dialog');if(dialog.open)dialog.close();
      if(showPage({text:text,url:r.url,ok:r.ok,redirected:r.redirected},dest,dest!==location.href,true))notify(r.ok?'':'Review the error shown below.');
    } catch(err) {
      notify('Request outcome is unverified. Check status before another attempt. '+err.message);
      // Retain disabled controls: a lost response must not invite blind replay.
    } finally {mutation=false;clearPreloads();}
  }
  async function control(link) {
    if(mutation||admissionPending||link.dataset.working)return;
    admissionPending=true;notify('Checking operation…');link.dataset.working='yes';link.setAttribute('aria-disabled','true');
    var startURL=location.href,url=new URL(link.href),action=url.searchParams.get('action');
    var review=['delete','install','unload-all','interrupt-all'].indexOf(action)!==-1;
    try {
      if(review){
        var r=await fetch(url.href,{credentials:'same-origin',cache:'no-store'}),html=new DOMParser().parseFromString(await r.text(),'text/html'),panel=html.querySelector('#main > section');
        if(!r.ok||r.redirected||!panel)throw Error('Operation unavailable. Refresh its status.');
        if(location.href!==startURL)return;
        var dialog=document.getElementById('operation-dialog');dialog.replaceChildren(panel);
        var cancel=panel.querySelector('a.btn');if(cancel){var b=document.createElement('button');b.type='button';b.className='btn';b.textContent='Cancel';b.addEventListener('click',function(){dialog.close();});cancel.replaceWith(b);}
        dialog.showModal();notify('');
      }else{
        var response=await fetch(url.href,{credentials:'same-origin',cache:'no-store',headers:{Accept:'application/json'}});
        if(!response.ok||response.redirected||!(response.headers.get('Content-Type')||'').includes('application/json'))throw Error('Operation unavailable. Refresh its status.');
        var values=await response.json();
        if(location.href!==startURL)return;
        var form=document.createElement('form');form.action='/controls/action';
        await submitForm(form,new URLSearchParams(values));
      }
    }catch(err){notify(err.message);}finally{admissionPending=false;delete link.dataset.working;link.removeAttribute('aria-disabled');}
  }
  document.addEventListener('submit',function(event){
    var form=event.target,path=new URL(form.getAttribute('action')||location.href,location.href).pathname,action=form.querySelector('[name=action]');
    if(event.defaultPrevented||!['/controls/action','/administration/action','/firmware/check','/benchmarks/start','/benchmarks/stop'].includes(path)||action?.value==='reveal-key')return;
    event.preventDefault();submitForm(form);
  });
  document.addEventListener('click',function(event){
    var link=event.target.closest('a[href]');
    if(!link||event.defaultPrevented||event.button!==0||event.metaKey||event.ctrlKey||event.shiftKey||event.altKey||link.target||link.hasAttribute('download'))return;
    var url=new URL(link.href);if(url.origin!==location.origin)return;
    if(url.pathname==='/controls/confirm'){event.preventDefault();control(link);return;}
    if(screens.indexOf(url.pathname)===-1||(url.pathname===location.pathname&&url.search===location.search&&url.hash))return;
    event.preventDefault();navigate(url.href,true);
  });
  ['pointerover','focusin','touchstart'].forEach(function(name){document.addEventListener(name,function(e){prefetch(e.target.closest('.nav-link'));},{passive:true});});
  // Stop background reads while mobile browsers suspend the tab. They resume
  // from current server state, never by replaying a command.
  document.body.addEventListener('htmx:beforeRequest',function(e){if(document.hidden)e.preventDefault();});
  document.addEventListener('visibilitychange',function(){if(document.hidden){clearPreloads();clearTimeout(firmwareTimer);}else watchFirmware();});
  window.addEventListener('pagehide',function(){clearPreloads();clearTimeout(firmwareTimer);if(navigation)navigation.abort();});
  addEventListener('popstate',function(){if(screens.indexOf(location.pathname)!==-1)navigate(location.href,false,true);});
  prepareScreen();applyTheme(storedPreference());

})();

(function(){"use strict";function apiBase(){document.querySelectorAll('[data-api-base]').forEach(function(el){el.value=location.origin+'/v1';});}document.addEventListener('click',function(e){var copy=e.target.closest('[data-copy]');if(copy){var source=document.getElementById(copy.dataset.copy);if(source&&navigator.clipboard){navigator.clipboard.writeText(source.value).then(function(){copy.textContent='Copied';}).catch(function(){copy.textContent='Select and copy the key';});}}var reveal=e.target.closest('[data-reveal]');if(reveal){var field=document.getElementById(reveal.dataset.reveal);if(field){field.type=field.type==='password'?'text':'password';}}});function clear(){document.querySelectorAll('[data-sensitive]').forEach(function(el){el.value='';el.removeAttribute('value');el.defaultValue='';});}window.addEventListener('pagehide',clear);document.addEventListener('htmx:beforeHistorySave',clear);document.addEventListener('htmx:afterSwap',apiBase);document.addEventListener('pocket:screen',apiBase);if(document.readyState==='loading'){document.addEventListener('DOMContentLoaded',apiBase);}else{apiBase();}}());

(function(){"use strict";document.addEventListener('submit',async function(event){var form=event.target;var action=form.querySelector('input[name="action"]');if(!action||action.value!=='reveal-key')return;event.preventDefault();var button=form.querySelector('button[type="submit"]');button.disabled=true;var notice=document.querySelector('[data-api-key-notice]');try{var response=await fetch(form.getAttribute('action'),{method:'POST',credentials:'same-origin',cache:'no-store',headers:{'Content-Type':'application/x-www-form-urlencoded','Accept':'application/json'},body:new URLSearchParams(new FormData(form))});if(!response.ok||response.headers.get('Content-Type').indexOf('application/json')===-1)throw new Error('refused');var value=await response.json();var input=document.querySelector('#revealed-api-key');input.value=value.key;document.querySelector('[data-api-key-result]').hidden=false;form.querySelector('[name="current"]').value='';notice.textContent='Key displayed for this screen. Refresh before another request.';}catch(e){notice.textContent='Key could not be displayed. Check your console password and refresh for a new confirmation.';}});})();
