chrome.runtime.onMessage.addListener((message,sender,reply)=>{
  if(sender.id!==chrome.runtime.id || sender.frameId!==0 || !/^[a-f0-9]{32}$/.test(message?.ticket)) return;
  const url=new URL(sender.url);
  const sources={grok:'https://grok.com/',openai:'https://platform.openai.com/settings/organization/billing/overview'};
  if(url.origin+url.pathname!==sources[message.reading?.provider]) return;
  fetch('http://127.0.0.1:17656/website-reading',{
    method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(message),
    credentials:'omit',redirect:'error',signal:AbortSignal.timeout(3000)
  }).then(r=>reply(r.ok)).catch(()=>reply(false));
  return true;
});
