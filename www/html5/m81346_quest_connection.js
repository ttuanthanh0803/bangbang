import {M81337Connection} from './m81337_connection.js';
import {QUEST_REQUEST,encodeQuestRequest,createQuestState,applyQuestReply} from './m81346_quest_protocol.js';

export class M81346Connection extends M81337Connection{
  emptyState(){return {...super.emptyState(),quest:createQuestState()};}
  withOutside(snapshot){return {...super.withOutside(snapshot),quest:this.cachedView('quest',this.state.quest,structuredClone)};}
  receive(packet,role,generation){
    if(generation!==this.generation)return;
    if(role==='GATE'&&packet.type==='quest'){
      const value=packet.quest,pending=this.questRequests?.get(value.request_id);
      const correlated=pending?.generation===generation&&pending.accountId===this.state.accountId&&pending.action===value.action;
      if(value.action==='changed'||correlated){
        this.state.quest=applyQuestReply(this.state.quest,value);
      }
    }
    super.receive(packet,role,generation);
  }
  questAction(action,values={}){
    return this.action('quest'+action,['lobby','room'],async(gate,generation)=>{
      const request_id=globalThis.crypto.randomUUID(),accountId=this.state.accountId;
      this.questRequests??=new Map();
      this.questRequests.set(request_id,{generation,accountId,action,...values});
      const frame=encodeQuestRequest(action,request_id,values);
      try{
        const packet=await this.request(gate,frame,p=>p.type==='quest'&&p.quest.request_id===request_id&&p.quest.action===action
          ||p.type==='systemError'&&p.requestId===QUEST_REQUEST,'xác nhận nhiệm vụ',15000);
        if(generation!==this.generation||accountId!==this.state.accountId)return null;
        if(packet.type==='systemError')throw new Error(packet.params?.join('\n')||'Server từ chối thao tác nhiệm vụ.');
        const reply=packet.quest;
        if(!reply.ok){
          const error=new Error(reply.error.message);
          error.code=reply.error.code;
          error.serverRejected=true;
          throw error;
        }
        return reply;
      }finally{
        this.questRequests.delete(request_id);
      }
    });
  }
  listQuests(){return this.questAction('list');}
  claimQuest(quest_id){return this.questAction('claim',{quest_id});}
  claimQuestChest(milestone){return this.questAction('claim_chest',{milestone});}
}
