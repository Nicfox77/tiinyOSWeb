import {sha256} from './noble-hashes/sha256.js';
const CHUNK=4*1024*1024;
const hex=b=>Array.from(b,x=>x.toString(16).padStart(2,'0')).join('');
const uuid=()=>hex(crypto.getRandomValues(new Uint8Array(16)));
const size=n=>n>=1024**3?(n/1024**3).toFixed(2)+' GiB':(n/1024**2).toFixed(1)+' MiB';
const el=(tag,text)=>{const e=document.createElement(tag);if(text!==undefined)e.textContent=text;return e;};
function init(){
 const root=document.querySelector('[data-imports-page]'),csrf=document.getElementById('imports-csrf');if(!root||!csrf||root.dataset.bound)return;root.dataset.bound='yes';
 const form=root.querySelector('#imports-upload'),urlForm=root.querySelector('#imports-url'),notice=root.querySelector('#imports-notice'),progress=root.querySelector('#imports-progress'),status=root.querySelector('#imports-upload-status');
 let resume=null,busy=false,paused=false,refreshing=false,last='',supportedURL='',inspection=new Map();
 const current=()=>document.contains(root),say=text=>{if(current())notice.textContent=text;};
 async function result(response){if(response.redirected||!(response.headers.get('Content-Type')||'').includes('application/json'))throw Error('Sign in again and inspect current uploads and jobs before retrying.');const data=await response.json();if(!response.ok)throw Error(data.error?.message||data.error||'Import request failed');return data;}
 async function api(action,payload={},chunk=null){
  const data=new FormData();data.set('csrf',csrf.value);data.set('action',action);
  if(['convert','register','unregister','delete','native-import'].includes(action)){
   const target=action==='native-import'?payload.url:payload.id,confirm=new URLSearchParams();confirm.set('csrf',csrf.value);confirm.set('action',action);confirm.set('target',target);
   const ticket=await result(await fetch('/imports/confirm',{method:'POST',body:confirm}));if(!window.confirm(ticket.message+'\n\nTarget: '+target))return null;data.set('ticket',ticket.ticket);data.set('confirmed','yes');
  }
  if(['create','verify'].includes(action)&&!payload.request_id)payload.request_id=uuid();data.set('payload',JSON.stringify(payload));if(chunk!==null)data.set('chunk',new Blob([chunk]),'chunk.bin');
  return result(await fetch('/imports/action',{method:'POST',body:data}));
 }
 function button(label,fn){const b=el('button',label);b.className='btn';b.type='button';b.addEventListener('click',async()=>{b.disabled=true;try{await fn();last='';await refresh();}catch(e){say(e.message);}finally{b.disabled=false;}});return b;}
 function details(lines){const d=el('details');d.append(el('summary','Progress and details'),el('pre',lines.join('\n')));return d;}
 function render(state){
  if(!state.available){say(state.message||'Uploader is unavailable');return;}
  const sessions=root.querySelector('#imports-sessions');sessions.replaceChildren();
  for(const s of (state.sessions||[]).sort((a,b)=>b.created_at-a.created_at)){
   const row=el('div');row.className='import-row';row.append(el('strong',s.name+' · '+s.state),el('p',size(s.uploaded_bytes)+' / '+size(s.total_bytes)+' · upload '+s.id));
   const actions=el('div');actions.className='import-actions';
   if(s.state!=='verified'){
    actions.append(button('Resume',()=>{resume=s.id;root.querySelector('#imports-resume-label').textContent='Resume '+s.name+' · '+s.id;form.elements.name.value=s.name;form.elements.files.value='';say('Reselect the same folder, then choose Upload folder.');form.scrollIntoView({block:'start'});}));
    actions.append(button('Verify completed upload',async()=>{await api('verify',{id:s.id});say('Full-file verification started. Follow Operations below.');}));
   }else{
    actions.append(button('Check compatibility',async()=>{const r=await api('inspect',{id:s.id});inspection.set(s.id,r);say(r.message+(r.missing?.length?' Missing: '+r.missing.slice(0,12).join(', '):''));}));
    if(inspection.get(s.id)?.supported)actions.append(button('Convert Z-Image',async()=>{const r=await api('convert',{id:s.id,name:s.name});if(r)say('Conversion accepted. Follow Operations below.');}));
   }
   actions.append(button('Remove source upload',async()=>{if(await api('delete',{id:s.id}))say('Uploaded source removed. Converted output and library models were retained.');}));row.append(actions);sessions.append(row);
  }
  if(!sessions.children.length)sessions.append(el('p','No model source folders uploaded.'));
  const requests=root.querySelector('#imports-requests');requests.replaceChildren();
  for(const r of state.requests||[]){const row=el('div');row.className='import-row';row.append(el('strong',r.action+' · '+r.state),el('p',r.args.name||r.args.url||r.args.id||r.id),el('p',r.message));if(r.log?.length)row.append(details(r.log));if(!['succeeded','failed'].includes(r.state))row.append(button('Observe outcome',async()=>{await api('observe',{id:r.id});say('Observing the existing operation. No command was resubmitted.');}));requests.append(row);}
  if(!requests.children.length)requests.append(el('p','No console import operations yet.'));
  const converted=root.querySelector('#imports-conversions');converted.replaceChildren();
  const jobs=state.jobs||[];for(const j of jobs.filter(j=>j.kind==='convert-z-image').sort((a,b)=>(b.started_at||0)-(a.started_at||0))){
   const row=el('div');row.className='import-row';row.append(el('strong',(j.name||j.id)+' · '+j.state),el('p',j.stage||j.error||'Conversion history'));
   if(j.state==='succeeded'){
    const registration=jobs.find(r=>r.kind==='register-local-model'&&r.conversion_id===j.id&&r.state==='succeeded');
    if(registration){row.append(el('p','Library model: '+registration.model_id));row.append(button('Remove imported model',async()=>{await api('unregister',{id:j.id});}));}
    else row.append(button('Add to model library',async()=>{await api('register',{id:j.id});}));
   }
   if(j.log_tail?.length)row.append(details(j.log_tail.slice(-20)));converted.append(row);
  }
  if(!converted.children.length)converted.append(el('p','No local conversions yet.'));
 }
 async function refresh(){if(!current()||document.hidden||refreshing)return;refreshing=true;try{const state=await result(await fetch('/imports/state',{cache:'no-store'}));const key=JSON.stringify(state);if(key!==last){render(state);last=key;}}catch(e){say(e.message);}finally{refreshing=false;}}
 form.addEventListener('submit',async event=>{
  event.preventDefault();if(busy)return;const files=Array.from(form.elements.files.files).map(file=>({file,path:(file.webkitRelativePath.split('/').slice(1).join('/')||file.name)})).filter(f=>!f.path.split('/').some(x=>x==='.git'||x==='.cache'));
  if(!files.length){say('Choose a model folder first.');return;}const name=form.elements.name.value.trim()||files[0].file.webkitRelativePath.split('/')[0];if(!name||name.length>100){say('Enter a model name of 1–100 characters.');return;}
  busy=true;paused=false;say('');form.querySelector('[type=submit]').disabled=true;root.querySelector('#imports-pause').disabled=false;progress.hidden=false;let id=resume,total=files.reduce((n,x)=>n+x.file.size,0),hashed=0;
  try{
   for(const f of files){const hash=sha256.create();for(let p=0;p<f.file.size;p+=CHUNK){if(paused||!current())throw Error('Upload paused.');hash.update(new Uint8Array(await f.file.slice(p,p+CHUNK).arrayBuffer()));status.textContent='Checking local files: '+size(hashed+Math.min(p+CHUNK,f.file.size))+' / '+size(total);progress.value=(hashed+Math.min(p+CHUNK,f.file.size))/Math.max(1,total);}f.sha256=hex(hash.digest());f.size=f.file.size;hashed+=f.size;}
   let session;if(id){session=await api('session',{id});const expected=new Map(session.files.map(f=>[f.path,f]));if(expected.size!==files.length||files.some(f=>{const old=expected.get(f.path);return !old||old.size!==f.size||old.sha256!==f.sha256;}))throw Error('The selected files do not match the saved upload manifest.');}
   else{id=uuid();session=await api('create',{request_id:id,name,files:files.map(({file,...rest})=>rest)});resume=id;root.querySelector('#imports-resume-label').textContent='Upload '+id;}
   if(session.state!=='verified'){
    const positions=new Map(session.files.map(f=>[f.path,f.uploaded]));let sent=Array.from(positions.values()).reduce((a,b)=>a+b,0);
    for(const f of files){for(let offset=positions.get(f.path)||0;offset<f.size;){if(paused||!current())throw Error('Upload paused.');const chunk=new Uint8Array(await f.file.slice(offset,offset+CHUNK).arrayBuffer());const r=await api('chunk',{id,path:f.path,offset,sha256:hex(sha256(chunk))},chunk);offset=r.uploaded;sent+=chunk.length;progress.value=sent/Math.max(1,total);status.textContent='Uploading: '+size(sent)+' / '+size(total)+' · '+id;}if(f.size===0)await api('chunk',{id,path:f.path,offset:0,sha256:hex(sha256(new Uint8Array()))},new Uint8Array());}
    if(paused||!current())throw Error('Upload paused.');await api('verify',{id});status.textContent='Full-file verification is running on the device. Follow Operations below.';
   }else status.textContent='This upload is already verified.';
  }catch(e){say(e.message+(id?' Upload id: '+id+'. Choose Resume and reselect the same folder.':''));}
  finally{busy=false;if(current()){form.querySelector('[type=submit]').disabled=false;root.querySelector('#imports-pause').disabled=true;last='';refresh();}}
 });
 root.querySelector('#imports-pause').addEventListener('click',()=>{paused=true;});root.querySelector('#imports-new').addEventListener('click',()=>{if(busy)return;resume=null;root.querySelector('#imports-resume-label').textContent='New upload';form.elements.files.value='';});
 urlForm.elements.url.addEventListener('input',()=>{supportedURL='';root.querySelector('#imports-native').disabled=true;});
 urlForm.addEventListener('submit',async event=>{event.preventDefault();const url=urlForm.elements.url.value.trim(),label=root.querySelector('#imports-url-result');try{label.textContent='Checking native toolkit compatibility…';const r=await api('inspect-url',{url});supportedURL=r.status==='supported'?url:'';root.querySelector('#imports-native').disabled=!supportedURL;label.textContent=r.status==='supported'?'The device reports a supported import path. Review the source and confirm Import to start.':(r.error?.message||r.import_support?.message||r.status||'Unsupported on this device');}catch(e){label.textContent=e.message;}});
 root.querySelector('#imports-native').addEventListener('click',async()=>{if(supportedURL!==urlForm.elements.url.value.trim())return;try{const r=await api('native-import',{url:supportedURL,description:urlForm.elements.description.value});if(r){say('Native URL import accepted. Follow Operations below.');last='';refresh();}}catch(e){say(e.message);}});
 refresh();const timer=setInterval(()=>{if(!current()){cleanup();}else refresh();},4000);
 function visibility(){if(!document.hidden)refresh();}
 function cleanup(){paused=true;clearInterval(timer);document.removeEventListener('visibilitychange',visibility);document.removeEventListener('pocket:leave',cleanup);}
 document.addEventListener('visibilitychange',visibility);document.addEventListener('pocket:leave',cleanup);
}
document.addEventListener('DOMContentLoaded',init);document.addEventListener('pocket:screen',init);if(document.readyState!=='loading')init();
