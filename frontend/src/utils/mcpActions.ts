const readActions = new Set(['applications.read','logs.read','config.read','jenkins.read'])
export function defaultMCPActions(allowed:string[]){return allowed.filter(a=>readActions.has(a))}
export function toggleMCPAction(current:string[],action:string,checked:boolean){
 const actions=new Set(current)
 if(checked){
  actions.add(action)
  if(action==='jenkins.trigger')actions.add('jenkins.read')
  if(action==='applications.configure'){actions.add('config.read');actions.add('pods.restart')}
 }else{
  actions.delete(action)
  if(action==='jenkins.read')actions.delete('jenkins.trigger')
  if(action==='config.read'||action==='pods.restart')actions.delete('applications.configure')
 }
 actions.add('applications.read')
 return [...actions]
}
