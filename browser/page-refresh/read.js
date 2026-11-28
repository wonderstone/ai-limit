// Isolated top frame, scoped by the manifest. Only a manual app refresh supplies a request.
(async () => {
  const ticket = /^#ai-limit-refresh=([a-f0-9]{32})$/.exec(location.hash)?.[1];
  if (!ticket || window !== top) return;
  const source = location.origin + location.pathname;
  const grok = source === 'https://grok.com/' && new URLSearchParams(location.search).get('_s') === 'usage';
  if (!grok && source !== 'https://platform.openai.com/settings/organization/billing/overview') return;
  const visible = el => el && el.getClientRects().length && getComputedStyle(el).visibility !== 'hidden';
  let openedMenu = false, openedSettings = false, openedUsage = false;
  function readGrok() {
    const heading = [...document.querySelectorAll('h1,h2,h3,h4,[role=heading]')].find(e=>visible(e) && /^Weekly Premium Limit$/i.test(e.innerText.trim()));
    const who = document.querySelector('[aria-label^="Account menu for "]');
    if (!heading) {
      // Grok can drop the deep link while the SPA is starting. Use the same visible menu as the user.
      const find = text => [...document.querySelectorAll('button,[role=menuitem],[role=tab]')].find(e=>visible(e) && e.innerText.trim()===text);
      const usage=find('Usage'), settings=find('Settings');
      if (usage && !openedUsage) { openedUsage=true; usage.click(); }
      else if (!openedUsage && settings && !openedSettings) {openedSettings=true;settings.click();}
      else if (!openedSettings && visible(who) && !openedMenu) {openedMenu=true;who.click();}
      return;
    }
    if (!who || new URLSearchParams(location.search).get('_s') !== 'usage') return;
    let block=heading;
    for(let i=0; i<6 && block;i++,block=block.parentElement){
      const m=block.innerText.match(/(\d+(?:\.\d+)?)%\s+used\s+Resets\s+([A-Za-z]+ \d{1,2}, \d{4}) at (\d{1,2}:\d{2} [AP]M)/i);
      if(m) return {provider:'grok',source:'https://grok.com/?_s=usage',account:who.getAttribute('aria-label').slice('Account menu for '.length).split(',')[0].trim(),used_percent:Number(m[1]),reset_time:new Date(m[2]+' '+m[3]).toISOString()};
    }
  }
  function readOpenAI(){
    const lines=document.body.innerText.split(/\n/).map(s=>s.trim()).filter(Boolean);
    const i=lines.findIndex(s=>s==='API credit balance');
    const m=i<0?null:/^\$(-?[\d,]+\.\d{2})$/.exec(lines[i+1]||'');
    const org=[...document.querySelectorAll('button')].find(b=>visible(b) && /\bOrganization\s*$/.test(b.innerText.trim()));
    if(!m || !org) return;
    const account=org.innerText.split(/\n/).map(s=>s.trim()).filter(s=>s && s!=='Organization').pop();
    const expiry=lines.join(' ').match(/Next expiration:\s*\$[\d,.]+\s+on\s+([A-Za-z]+ \d{1,2}, \d{4})/i);
    const reading={provider:'openai',source,account,currency:'USD',total:Number(m[1].replace(/,/g,''))};
    if(expiry) reading.next_expiry=new Date(expiry[1]+' 12:00 GMT').toISOString().slice(0,10);
    return reading;
  }
  for(let i=0;i<80;i++){
    await new Promise(resolve=>setTimeout(resolve,300));
    if(!document.body || location.origin+location.pathname!==source) continue;
    const r=grok?readGrok():readOpenAI();
    if(!r) continue;
    const ok=await chrome.runtime.sendMessage({ticket,reading:{...r,format:'ai-limit.page/v1',observed_at:new Date().toISOString()}});
    if(ok && location.hash==='#ai-limit-refresh='+ticket) history.replaceState(history.state,'',location.pathname+location.search);
    return;
  }
})();
