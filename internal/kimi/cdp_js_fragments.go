package kimi

const jsClawSources = `const sources=globalThis.clawBridgeAPI?.byokSources;`

const jsByokReadSnapshot = `
const readByokSnapshot=async sources=>{
  const reply=await sources.list();
  if(reply&&typeof reply==="object"&&reply.ok===false){
    return {ok:false,list:null,reasonCode:typeof reply.reasonCode==="string"&&reply.reasonCode?reply.reasonCode:"failed",detail:reply.detail};
  }
  return {ok:reply?.ok===true,list:reply?.ok===true?reply.value:null,reasonCode:"",detail:undefined};
};`

const jsByokGatewayOwnership = `
const gatewayAddress=value=>String(value??"").trim().replace(/\/models\/api\.json\/?$/i,"").replace(/\/+$/,"").toLowerCase();
const loopback=value=>{
  const match=/^http:\/\/(?:127\.0\.0\.1|localhost|\[::1\]):([0-9]{1,5})\/v1(?:\/models\/api\.json)?\/?$/i.exec(String(value??"").trim());
  return !!match&&Number(match[1])>0&&Number(match[1])<=65535;
};`

const jsByokOtherPending = `
const hasOtherPending=(snapshot,owns,assumePending)=>snapshot.sources.some(source=>{
  if(owns(source))return false;
  if(Array.isArray(source?.models))return source.models.some(model=>model?.status==="pending");
  return assumePending&&snapshot.applyState!==undefined&&!["applied","idle","ready"].includes(snapshot.applyState);
});`

const jsByokApplyPending = `
const applyByokPending=async pending=>{
  const reply=await pending;
  return {ok:reply?.ok===true,value:reply?.value,reasonCode:reply?.reasonCode};
};`

const jsRecordPick = `
function record(value){return value&&typeof value==="object"&&!Array.isArray(value);}
function pick(value,keys){
  if(!record(value))throw new Error();
  var result={};
  for(var key of keys){
    if(!Object.prototype.hasOwnProperty.call(value,key))continue;
    var field=value[key];
    if(Array.isArray(field)){
      if(field.length>256||field.some(function(item){return typeof item!=="string"||item.length>1024;}))throw new Error();
      result[key]=field.slice();
    }else if(field===null||typeof field==="number"||typeof field==="boolean"||typeof field==="string"&&field.length<=4096){
      result[key]=field;
    }else throw new Error();
  }
  return result;
}`

const jsClawModelImportCheck = `
const canImportModels=api=>{
  const sources=api?.byokSources;
  return typeof api?.importByokModels === "function" || (typeof sources?.list === "function" && typeof sources.preview === "function" && typeof sources.save === "function");
};`

const jsDesktopBridge = `globalThis.__KIMI_DESKTOP_BRIDGE`

const jsDesktopStorageSnapshot = `
const readDesktopStorageSnapshot=()=>globalThis.__KIMI_DESKTOP_BRIDGE.getLocalStorageSnapshot();`

const jsDisposeAccountProbe = `
const disposeAccountProbe=probe=>{
  if(probe&&typeof probe.dispose==="function"){try{probe.dispose();}catch(error){}}
};`

const jsStringValue = `
const stringValue=value=>typeof value==="string"?value:"";`
