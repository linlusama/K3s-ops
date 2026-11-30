export type LogRange = '5m'|'15m'|'30m'|'1h'|'6h'|'24h'|'7d'|'all'|'custom'
export const logTimeOptions=[{value:'5m',label:'最近 5 分钟'},{value:'15m',label:'最近 15 分钟'},{value:'30m',label:'最近 30 分钟'},{value:'1h',label:'最近 1 小时'},{value:'6h',label:'最近 6 小时'},{value:'24h',label:'最近 24 小时'},{value:'7d',label:'最近 7 天'},{value:'all',label:'全部保留日志'},{value:'custom',label:'自定义起止时间'}]
export interface LogTimeSelection {range:LogRange;start?:string;end?:string}
export function localDateTimeInput(date:Date){const p=(n:number)=>String(n).padStart(2,'0');return `${date.getFullYear()}-${p(date.getMonth()+1)}-${p(date.getDate())}T${p(date.getHours())}:${p(date.getMinutes())}:${p(date.getSeconds())}`}
export function logTimeSelection(range:LogRange,start:string,end:string,now=Date.now()):{value?:LogTimeSelection;error:string}{
 if(range!=='custom')return {value:{range},error:''}
 const a=new Date(start).getTime(),b=new Date(end).getTime()
 if(!start||!Number.isFinite(a))return {error:'请选择有效的开始时间。'}
 if(!end||!Number.isFinite(b))return {error:'请选择有效的结束时间。'}
 if(a>=b)return {error:'开始时间必须早于结束时间。'}
 if(b>now+5000)return {error:'结束时间不能晚于当前时间。'}
 if(b-a>7*86400000)return {error:'单次查询的时间跨度不能超过 7 天。'}
 return {value:{range,start:new Date(a).toISOString(),end:new Date(b).toISOString()},error:''}
}
export function splitContainerLog(line:string){const i=line.indexOf(' '),value=i<0?'':line.slice(0,i),date=new Date(value);if(!/^\d{4}-\d{2}-\d{2}T/.test(value)||!Number.isFinite(date.getTime()))return {time:'',body:line};const p=(v:number)=>String(v).padStart(2,'0');return {time:`${p(date.getMonth()+1)}-${p(date.getDate())} ${p(date.getHours())}:${p(date.getMinutes())}:${p(date.getSeconds())}`,body:line.slice(i+1)}}
