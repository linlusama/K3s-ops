package io.k3sops.skywalking;

import org.apache.skywalking.apm.agent.core.context.ContextManager;
import org.apache.skywalking.apm.agent.core.context.tag.Tags;
import org.apache.skywalking.apm.agent.core.context.trace.AbstractSpan;

public final class BodyCapture {
    static boolean enabled(){return "true".equalsIgnoreCase(System.getenv("SW_K3SOPS_CAPTURE_REQUEST_BODY"));}
    static AbstractSpan current(){return ContextManager.isActive()?ContextManager.activeSpan():null;}
    static void capture(AbstractSpan span,Object argument){
        if(span==null||argument==null||!enabled())return;
        try{
            String json=SafeJson.encode(argument);
            span.tag(Tags.ofKey("http.request.body"),json);
            span.tag(Tags.ofKey("k3sops.request.body.source"),"decoded-argument");
        }catch(Exception ignored){/* Capture must never fail a business request. */}
    }
}
