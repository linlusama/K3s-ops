// Literal text highlighting: user queries and log payloads never become HTML or regexes.
export function highlightLog(text: string, keyword: string): {text: string; match: boolean}[] {
  const query=keyword.trim().toLowerCase()
  if(!query)return [{text,match:false}]
  const lower=text.toLowerCase(),parts:{text:string;match:boolean}[]=[]
  let offset=0,index=lower.indexOf(query)
  while(index>=0){
    if(index>offset)parts.push({text:text.slice(offset,index),match:false})
    parts.push({text:text.slice(index,index+query.length),match:true})
    offset=index+query.length;index=lower.indexOf(query,offset)
  }
  if(offset<text.length)parts.push({text:text.slice(offset),match:false})
  return parts
}
