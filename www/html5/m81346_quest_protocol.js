/* Versioned HTML5/offline quest extension (C60010 / S60011).
 * Currency/bag/exp updates continue to arrive through native packets. */
import {Reader,Writer} from './protocol.js';
import {encodeFrame} from './sixcube.js';

export const QUEST_REQUEST=60010,QUEST_REPLY=60011;
const object=value=>value!==null&&typeof value==='object'&&!Array.isArray(value);
const integer=(value,max=0x7fffffff)=>Number.isSafeInteger(value)&&value>=0&&value<=max;
const requestId=value=>typeof value==='string'&&/^[A-Za-z0-9_-]{1,64}$/.test(value);

function requireValue(ok){if(!ok)throw new RangeError('Phản hồi nhiệm vụ không hợp lệ.');}

export function encodeQuestRequest(action,request_id,values={}){
  if(!['list','claim','claim_chest'].includes(action)||!requestId(request_id)){
    throw new RangeError('Yêu cầu nhiệm vụ không hợp lệ.');
  }
  const data={v:1,request_id,action};
  if(action==='claim'){
    if(!integer(values.quest_id)||values.quest_id<=0)throw new RangeError('Mã nhiệm vụ không hợp lệ.');
    data.quest_id=values.quest_id;
  }else if(action==='claim_chest'){
    if(![20,40,60,80,100].includes(values.milestone))throw new RangeError('Mốc rương năng động không hợp lệ.');
    data.milestone=values.milestone;
  }
  return encodeFrame(QUEST_REQUEST,new Writer().string(JSON.stringify(data)).finish());
}

export function decodeQuestPacket({msgId,payload}){
  if(msgId!==QUEST_REPLY)return null;
  const reader=new Reader(payload,msgId),value=JSON.parse(reader.string());
  requireValue(reader.remaining===0&&object(value)&&value.v===1&&typeof value.ok==='boolean'
    &&['list','claim','claim_chest','changed'].includes(value.action));
  requireValue(value.action==='changed'?value.request_id===''&&value.ok:requestId(value.request_id));
  if(!value.ok){
    requireValue(object(value.error)&&typeof value.error.code==='string'&&typeof value.error.message==='string');
  }else{
    requireValue(integer(value.daily_fizz)&&integer(value.claimable_count));
    if(value.action!=='changed'){
      requireValue(Array.isArray(value.quests)&&Array.isArray(value.daily_chests));
    }
  }
  return {msgId,type:'quest',quest:value};
}

export const createQuestState=()=>({
  revision:0,
  period_key:'',
  daily_fizz:0,
  daily_chests:[],
  claimable_count:0,
  quests:[],
  received:false,
});

export function applyQuestReply(state,value){
  if(!value.ok)return state;
  return {
    ...state,
    revision:state.revision+1,
    period_key:value.period_key??state.period_key,
    daily_fizz:value.daily_fizz??state.daily_fizz,
    daily_chests:value.daily_chests??state.daily_chests,
    claimable_count:value.claimable_count??0,
    quests:value.quests??state.quests,
    received:true,
  };
}
