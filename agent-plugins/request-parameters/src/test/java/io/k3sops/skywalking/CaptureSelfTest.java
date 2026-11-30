package io.k3sops.skywalking;

import java.nio.charset.StandardCharsets;
import java.util.*;
import java.util.concurrent.atomic.AtomicInteger;
import org.springframework.core.MethodParameter;
import org.springframework.core.io.buffer.DefaultDataBufferFactory;
import org.springframework.http.codec.json.Jackson2JsonDecoder;
import org.springframework.http.codec.DecoderHttpMessageReader;
import org.springframework.http.converter.json.MappingJackson2HttpMessageConverter;
import org.springframework.mock.web.MockHttpServletRequest;
import org.springframework.mock.http.server.reactive.MockServerHttpRequest;
import org.springframework.mock.web.server.MockServerWebExchange;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.context.request.ServletWebRequest;
import org.springframework.web.method.support.ModelAndViewContainer;
import org.springframework.web.servlet.mvc.method.annotation.RequestResponseBodyMethodProcessor;
import org.springframework.web.reactive.BindingContext;
import org.springframework.web.reactive.result.method.annotation.RequestBodyMethodArgumentResolver;
import org.apache.skywalking.apm.agent.core.context.*;
import org.apache.skywalking.apm.agent.core.context.trace.*;
import org.apache.skywalking.apm.network.trace.component.ComponentsDefine;
import reactor.core.publisher.Flux;
import reactor.core.publisher.Mono;

/** Real Spring/Jackson/Reactor + the real agent. No business data or endpoints. */
public class CaptureSelfTest {
 public static class Payload {public Long id;public String password;public String name;public String getUnrelated(){throw new AssertionError("DTO getter invoked by capture");}}
 public void handle(@RequestBody Payload payload){}
 public void reactive(@RequestBody Mono<Payload> payload){}
 public void stream(@RequestBody Flux<Payload> payload){}
 static final String JSON="{\"id\":9223372036854775806,\"password\":\"synthetic-never-export\",\"name\":\"codex-json-capture\"}";
 static void root(String name){AbstractSpan span=ContextManager.createEntrySpan(name,new ContextCarrier());span.setComponent(ComponentsDefine.TOMCAT);SpanLayer.asHttp(span);span.tag("http.method","POST");span.tag("http.url","http://capture-selftest/"+name);}
 static String encode(Object value)throws Exception{return (String)org.apache.skywalking.apm.agent.core.plugin.loader.AgentClassLoader.getDefault().loadClass("io.k3sops.skywalking.SafeJson").getMethod("encode",Object.class).invoke(null,value);}
 public static void main(String[] args)throws Exception{
  Payload p=new Payload();p.id=9223372036854775806L;p.password="synthetic-never-export";p.name="codex-json-capture";
  String encoded=encode(p);if(encoded.contains("synthetic-never-export")||!encoded.contains("9223372036854775806")||!encoded.contains("codex-json-capture"))throw new AssertionError("masking or integer precision failed");
  Map<String,Object> cycle=new HashMap<String,Object>();cycle.put("self",cycle);String cyclic=encode(cycle);if(cyclic.length()>8192)throw new AssertionError("unbounded cycle");
  Map<String,Object> large=new LinkedHashMap<String,Object>();for(int i=0;i<200;i++)large.put("field"+i,Collections.nCopies(50,"long-value"));if(encode(large).getBytes(StandardCharsets.UTF_8).length>8192)throw new AssertionError("unbounded capture");
  MethodParameter parameter=new MethodParameter(CaptureSelfTest.class.getMethod("handle",Payload.class),0);
  MockHttpServletRequest request=new MockHttpServletRequest();request.setMethod("POST");request.setContentType("application/json");request.setContent(JSON.getBytes(StandardCharsets.UTF_8));
  RequestResponseBodyMethodProcessor processor=new RequestResponseBodyMethodProcessor(Collections.singletonList(new MappingJackson2HttpMessageConverter()));
  root("mvc-json-selftest");String mvc=ContextManager.getGlobalTraceId();
  Object result=processor.resolveArgument(parameter,new ModelAndViewContainer(),new ServletWebRequest(request),null);
  if(!(result instanceof Payload)||!((Payload)result).id.equals(p.id))throw new AssertionError("business return value changed");ContextManager.stopSpan();
  AtomicInteger subscriptions=new AtomicInteger();
  MockServerHttpRequest incoming=MockServerHttpRequest.post("/reactive-selftest").contentType(org.springframework.http.MediaType.APPLICATION_JSON).body(Flux.defer(()->{subscriptions.incrementAndGet();return Flux.just(DefaultDataBufferFactory.sharedInstance.wrap(JSON.getBytes(StandardCharsets.UTF_8)));}));
  RequestBodyMethodArgumentResolver resolver=new RequestBodyMethodArgumentResolver(Collections.singletonList(new DecoderHttpMessageReader<Object>(new Jackson2JsonDecoder())) ,org.springframework.core.ReactiveAdapterRegistry.getSharedInstance());
  root("reactive-json-selftest");String reactive=ContextManager.getGlobalTraceId();
  MethodParameter rp=new MethodParameter(CaptureSelfTest.class.getMethod("reactive",Mono.class),0);
  Object body=resolver.resolveArgument(rp,new BindingContext(),MockServerWebExchange.from(incoming)).block();
  Payload decoded=(Payload)((Mono<?>)body).block();if(!decoded.id.equals(p.id)||subscriptions.get()!=1)throw new AssertionError("reactive body subscribed twice or changed");ContextManager.stopSpan();
  root("stream-excluded-selftest");String stream=ContextManager.getGlobalTraceId();
  MethodParameter fp=new MethodParameter(CaptureSelfTest.class.getMethod("stream",Flux.class),0);
  Object flux=resolver.resolveArgument(fp,new BindingContext(),MockServerWebExchange.from(MockServerHttpRequest.post("/stream").contentType(org.springframework.http.MediaType.APPLICATION_JSON).body(JSON))).block();
  if(((Flux<?>)flux).collectList().block().size()!=1)throw new AssertionError("Stream semantics changed");ContextManager.stopSpan();
  System.out.println("SELFTEST_MVC_TRACE="+mvc);System.out.println("SELFTEST_REACTIVE_TRACE="+reactive);System.out.println("SELFTEST_STREAM_TRACE="+stream);System.out.println("SELFTEST_PASSED=masking,precision,bounds,mvc,reactive,single-subscription,stream-exclusion");Thread.sleep(8000);
 }
}
