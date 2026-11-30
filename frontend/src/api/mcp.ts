import {get,post,del} from './http'
import type {AccessUser,DataScope} from './access'
export interface MCPToken {id:string;ownerId:string;username:string;name:string;purpose:string;actions:string[];inheritWebPermissions?:boolean;limits:{clusters:string[];scope:DataScope};createdAt:string;expiresAt:string;revokedAt?:string;lastUsedAt?:string;status?:string}
export interface MCPOptions {user:AccessUser;enabled:boolean;actions:string[];roleScope:DataScope|null;namespaces:string[];businesses:string[];clusterId:string;publicURL:string;secure:boolean;transportAllowed?:boolean;downloads:string[];caURL:string}
export const mcpApi={
 options:()=>get<MCPOptions>('/api/v1/me/mcp'),
 tokens:()=>get<MCPToken[]>('/api/v1/me/mcp-tokens'),
 create:(body:unknown)=>post<{record:MCPToken;token:string}>('/api/v1/me/mcp-tokens',body),
 revoke:(id:string)=>del('/api/v1/me/mcp-tokens/'+encodeURIComponent(id)),
 adminTokens:(userID:string)=>get<MCPToken[]>('/api/v1/access/users/'+encodeURIComponent(userID)+'/mcp-tokens'),
 adminRevoke:(userID:string,id:string)=>del('/api/v1/access/users/'+encodeURIComponent(userID)+'/mcp-tokens/'+encodeURIComponent(id)),
}
export const mcpActionNames:Record<string,string>={'applications.read':'查看应用与诊断','logs.read':'查询日志与联合排查','config.read':'查询脱敏环境变量','applications.configure':'新增、修改环境变量','pods.restart':'允许环境变量生效时滚动重启','jenkins.read':'查看流水线与发布结果','jenkins.trigger':'构建并发布应用'}
export function mcpTokenState(t:MCPToken){if(t.revokedAt||t.status==='revoked')return '已撤销';if((t.status==='invalidated'||t.status==='account-changed'))return '账号凭据已变更';if(new Date(t.expiresAt).getTime()<=Date.now()||t.status==='expired')return '已过期';return '有效'}
