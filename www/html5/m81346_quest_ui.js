import {element,actionButton,numberText} from './m8_ui_helpers.js';
import {createNativePanel} from './m81_native_panel.js';

const TABS=[
  {id:'daily',label:'Hằng ngày'},
  {id:'main',label:'Chính tuyến'},
  {id:'growth',label:'Trưởng thành'},
];

const STATUS_ORDER={claimable:0,active:1,locked:2,claimed:3};
const STATUS_LABELS={claimable:'Nhận thưởng',active:'Đang làm',locked:'Chưa mở',claimed:'Đã nhận'};

export class M81346Quests{
  constructor({host,client,assets,onClose=()=>{}}){
    Object.assign(this,{host,client,assets,onClose});
    this.generation=client.generation;
    this.accountId=client.state.accountId;
    this.snapshot=null;
    this.pending='';
    this.tab='daily';
    this.notice='';
    this.noticeError=false;
    this.disposed=false;
    this.started=false;
    this.lastKey='';

    const style=element('link');
    style.rel='stylesheet';
    const url=new URL('./m81346_quest.css',import.meta.url);
    url.search=new URL(import.meta.url).search;
    style.href=url.href;

    const panelAssets={...assets?.panels?.assets,...assets?.ui?.assets};
    this.panel=createNativePanel({assets:panelAssets,width:860,height:552,kind:'box1',state:'BOTTOM_BAR'});
    this.panel.root.classList.add('m81346-quest-frame');
    this.panel.root.setAttribute('role','dialog');
    this.panel.root.setAttribute('aria-modal','true');
    this.panel.root.setAttribute('aria-label','Nhiệm vụ');

    this.body=element('section',null,'m81346-quest-body');
    this.panel.content.append(this.body);

    this.close=actionButton('×',()=>this.requestClose(),{className:'m81346-quest-close',title:'Đóng nhiệm vụ',testId:'quest-close'});
    this.close.setAttribute('aria-label','Đóng nhiệm vụ');
    this.panel.root.append(this.close);
    this.host.replaceChildren(style,this.panel.root);

    this.keydown=event=>{
      if(event.key==='Escape'){event.preventDefault();event.stopPropagation();this.requestClose();}
    };
    this.panel.root.addEventListener('keydown',this.keydown);
    this.close.focus();
  }

  live(){return !this.disposed&&this.generation===this.client.generation&&this.accountId===this.client.state.accountId;}
  get available(){return this.live()&&this.snapshot?.phase==='ready'&&['lobby','room'].includes(this.snapshot?.play?.phase)&&!this.snapshot?.play?.busy&&!this.pending;}

  update(snapshot){
    this.snapshot=snapshot;
    if(!this.live())return;
    const key=JSON.stringify([snapshot.quest?.revision,snapshot.play?.busy,snapshot.play?.phase,this.pending,this.tab,this.notice]);
    if(key!==this.lastKey){this.lastKey=key;this.render();}
    if(!this.started&&this.available){
      this.started=true;
      queueMicrotask(()=>{if(this.live())this.refresh();});
    }
  }

  async perform(kind,work){
    if(!this.available)return null;
    this.pending=kind;
    this.notice='';
    this.noticeError=false;
    this.render();
    try{
      const result=await work();
      if(!this.live()||!result)return null;
      return result;
    }catch(error){
      if(this.live()){this.notice=error.message;this.noticeError=true;}
      return null;
    }finally{
      if(this.live()){this.pending='';this.render();}
    }
  }

  async refresh(){
    await this.perform('list',()=>this.client.listQuests());
  }

  async claim(quest){
    if(!this.available||quest.status!=='claimable')return;
    const result=await this.perform('claim',()=>this.client.claimQuest(quest.id));
    if(result&&this.live()){
      this.notice=`Đã nhận thưởng nhiệm vụ "${quest.title}".`;
      this.noticeError=false;
      this.render();
    }
  }

  async claimChest(chest){
    if(!this.available||!chest.claimable||chest.claimed)return;
    const result=await this.perform('claim_chest',()=>this.client.claimQuestChest(chest.milestone));
    if(result&&this.live()){
      this.notice=`Đã mở rương năng động mốc ${chest.milestone}!`;
      this.noticeError=false;
      this.render();
    }
  }

  requestClose(){
    if(this.pending){this.notice='Đang chờ server xác nhận...';this.render();return;}
    this.onClose();
  }

  render(){
    if(!this.live())return;
    const state=this.snapshot?.quest||{daily_fizz:0,daily_chests:[],quests:[],claimable_count:0};
    this.body.replaceChildren();
    this.close.disabled=!!this.pending;

    const header=element('div',null,'m81346-quest-header');
    const title=element('h2','NHIỆM VỤ','m81346-quest-title');
    const tabs=element('nav',null,'m81346-quest-tabs');
    tabs.setAttribute('aria-label','Danh mục nhiệm vụ');

    for(const t of TABS){
      const claimCount=state.quests.filter(q=>q.category===t.id&&q.status==='claimable').length
        +(t.id==='daily'?state.daily_chests.filter(c=>c.claimable&&!c.claimed).length:0);
      const btn=actionButton(t.label,()=>{if(!this.available)return;this.tab=t.id;this.notice='';this.render();},
        {disabled:!this.available,className:'m81346-quest-tab',testId:`quest-tab-${t.id}`});
      btn.setAttribute('aria-pressed',String(this.tab===t.id));
      if(claimCount>0)btn.append(element('span',String(claimCount),'m81346-quest-badge'));
      tabs.append(btn);
    }

    const refreshBtn=actionButton('Làm mới',()=>this.refresh(),{disabled:!this.available,className:'m81346-quest-refresh',testId:'quest-refresh'});
    header.append(title,tabs,refreshBtn);
    this.body.append(header);

    if(this.tab==='daily'){
      const dailyBar=element('section',null,'m81346-quest-daily-bar');
      const top=element('div',null,'m81346-quest-daily-top');
      top.append(element('span','Năng động hôm nay'),element('strong',`${numberText(state.daily_fizz)} / 100 điểm`));
      const chests=element('div',null,'m81346-quest-chests');
      for(const c of state.daily_chests){
        const st=c.claimed?'claimed':c.claimable?'claimable':'locked';
        const btn=actionButton('',()=>this.claimChest(c),{
          disabled:!this.available||st!=='claimable',
          className:'m81346-quest-chest',
          testId:`quest-chest-${c.milestone}`,
        });
        btn.dataset.state=st;
        btn.append(
          element('strong',`Mốc ${c.milestone}`),
          element('span',`${numberText(c.silver)} Bạc · ${numberText(c.voucher)} Lễ kim`),
          element('small',c.claimed?'Đã mở':c.claimable?'Bấm để nhận':'Chưa đủ điểm'),
        );
        chests.append(btn);
      }
      dailyBar.append(top,chests);
      this.body.append(dailyBar);
    }

    const list=element('div',null,'m81346-quest-list');
    const filtered=state.quests
      .filter(q=>q.category===this.tab)
      .sort((a,b)=>(STATUS_ORDER[a.status]??9)-(STATUS_ORDER[b.status]??9)||a.id-b.id);

    if(filtered.length===0){
      list.append(element('p','Không có nhiệm vụ nào trong mục này.','m81346-quest-empty'));
    }else{
      for(const q of filtered){
        const card=element('article',null,'m81346-quest-card');
        card.dataset.status=q.status;

        const info=element('div',null,'m81346-quest-info');
        const cardTop=element('div',null,'m81346-quest-card-top');
        cardTop.append(element('strong',q.title));
        if(q.level_min>0)cardTop.append(element('span',`Yêu cầu Lv.${q.level_min}`,'m81346-quest-reward-pill'));
        info.append(cardTop);

        const descText=q.desc||q.check_desc||'';
        if(descText)info.append(element('div',descText,'m81346-quest-card-desc'));

        const progWrap=element('div',null,'m81346-quest-progress-wrap');
        const bar=element('div',null,'m81346-quest-progress-bar');
        const fill=element('div',null,'m81346-quest-progress-fill');
        const pct=q.target>0?Math.min(100,Math.round((q.progress/q.target)*100)):0;
        fill.style.width=`${pct}%`;
        bar.append(fill);
        progWrap.append(bar,element('span',`${numberText(q.progress)} / ${numberText(q.target)}`,'m81346-quest-progress-text'));
        info.append(progWrap);

        const rewards=element('div',null,'m81346-quest-rewards');
        if(q.reward_fizz>0)rewards.append(element('span',`+${numberText(q.reward_fizz)} Năng động`,'m81346-quest-reward-pill'));
        if(q.reward_exp>0)rewards.append(element('span',`+${numberText(q.reward_exp)} EXP`,'m81346-quest-reward-pill'));
        if(q.reward_silver>0)rewards.append(element('span',`+${numberText(q.reward_silver)} Bạc`,'m81346-quest-reward-pill'));
        for(const it of q.items||[]){
          const label=this.assets?.garage?.items?.[String(it.item_id)]?.name||it.name||`Vật phẩm #${it.item_id}`;
          rewards.append(element('span',`${label} ×${numberText(it.count)}`,'m81346-quest-reward-pill'));
        }
        if(rewards.childNodes.length>0)info.append(rewards);

        const claimBtn=actionButton(STATUS_LABELS[q.status]||'Nhận',()=>this.claim(q),{
          disabled:!this.available||q.status!=='claimable',
          className:'m81346-quest-claim',
          testId:`quest-claim-${q.id}`,
        });
        claimBtn.dataset.status=q.status;

        card.append(info,claimBtn);
        list.append(card);
      }
    }

    const notice=element('div',this.notice||'','m81346-quest-notice');
    notice.dataset.error=String(this.noticeError);
    this.body.append(list,notice);
  }

  dispose(){
    this.disposed=true;
    this.panel.root.removeEventListener('keydown',this.keydown);
    this.host.replaceChildren();
  }
}
