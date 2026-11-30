/** Write during the originating click so HTTP pages retain user activation. */
export async function copyText(text:string):Promise<void>{
 if(globalThis.isSecureContext&&typeof globalThis.navigator?.clipboard?.writeText==='function'){
  try{await navigator.clipboard.writeText(text);return}catch{/* Try the selected-text path when the modern API is denied. */}
 }
 const doc=globalThis.document
 if(!doc?.body||typeof doc.execCommand!=='function')throw new Error('浏览器不支持自动复制，请选中文字手动复制。')
 const previous=doc.activeElement as HTMLElement|null,selection=doc.getSelection()
 const ranges=selection?Array.from({length:selection.rangeCount},(_,i)=>selection.getRangeAt(i).cloneRange()):[]
 const input=previous instanceof HTMLInputElement||previous instanceof HTMLTextAreaElement?previous:null
 const caret=input?{start:input.selectionStart,end:input.selectionEnd,direction:input.selectionDirection}:null
 // Keep the temporary field inside the active modal, including native dialogs
 // and application focus/inert boundaries. No markup is created from the text.
 const dialogs=Array.from(doc.querySelectorAll<HTMLElement>('[role="dialog"],dialog[open]')).filter(el=>!el.closest('[inert]')&&el.getClientRects().length>0)
 const host=previous?.closest<HTMLElement>('[role="dialog"],dialog[open]')||dialogs.at(-1)||doc.body
 const field=doc.createElement('textarea');field.value=text;field.readOnly=true;field.tabIndex=-1;field.setAttribute('aria-label','复制内容')
 field.style.cssText='position:fixed;top:0;left:0;width:1px;height:1px;padding:0;border:0;opacity:0;font-size:16px;pointer-events:none'
 let copied=false
 try{
  host.appendChild(field);field.focus({preventScroll:true});field.select();field.setSelectionRange(0,text.length)
  copied=doc.execCommand('copy')
 }finally{
  field.remove()
  if(previous?.isConnected)previous.focus({preventScroll:true})
  if(input?.isConnected&&caret?.start!=null&&caret.end!=null)input.setSelectionRange(caret.start,caret.end,caret.direction||undefined)
  if(selection){selection.removeAllRanges();for(const range of ranges)if(range.commonAncestorContainer.isConnected)selection.addRange(range)}
 }
 if(!copied)throw new Error('浏览器未允许自动复制，请选中文字手动复制。')
}
