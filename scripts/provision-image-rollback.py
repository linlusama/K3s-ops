#!/usr/bin/env python3
"""Render a sandboxed Jenkins job from a reviewed namespace/workload allowlist.
This script writes files only. Validate and install config.xml via Jenkins separately.
"""
import argparse,json,pathlib,re,xml.etree.ElementTree as ET
p=argparse.ArgumentParser();p.add_argument('--targets',required=True);p.add_argument('--output',required=True);a=p.parse_args()
root=pathlib.Path(__file__).resolve().parents[1];targets=json.loads(pathlib.Path(a.targets).read_text())
for key,item in targets.items():
 if not re.fullmatch(r'[a-z0-9][a-z0-9.-]*/[a-z0-9][a-z0-9.-]*',key):raise ValueError('Invalid workload')
 if not re.fullmatch(r'[a-z0-9][a-z0-9-]*',item['container']):raise ValueError('Invalid container')
 if not re.fullmatch(r'[a-zA-Z0-9.:_-]+/[a-zA-Z0-9/_-]+',item['repository']):raise ValueError('Invalid repository')
def groovy(v):
 if isinstance(v,dict):return '['+','.join(json.dumps(k)+':'+groovy(x) for k,x in v.items())+']'
 return json.dumps(v)
script=(root/'docs/jenkins/image-rollback.groovy').read_text().replace('__ROLLBACK_ALLOWLIST__',groovy(targets))
out=pathlib.Path(a.output);out.mkdir(parents=True,exist_ok=True);(out/'Jenkinsfile').write_text(script)
job=ET.Element('flow-definition',{'plugin':'workflow-job'});ET.SubElement(job,'description').text='K3s Ops managed image rollback v1; explicit digest; allowlisted workloads only.'
ET.SubElement(job,'keepDependencies').text='false';properties=ET.SubElement(job,'properties');params=ET.SubElement(ET.SubElement(properties,'hudson.model.ParametersDefinitionProperty'),'parameterDefinitions')
for name in ['NAMESPACE','DEPLOYMENT','CONTAINER','TARGET_IMAGE','EXPECTED_IMAGE','EXPECTED_UID','EXPECTED_VERSION','RELEASE_ID']:
 d=ET.SubElement(params,'hudson.model.StringParameterDefinition');ET.SubElement(d,'name').text=name;ET.SubElement(d,'defaultValue').text='';ET.SubElement(d,'trim').text='true'
d=ET.SubElement(params,'hudson.model.BooleanParameterDefinition');ET.SubElement(d,'name').text='CHECK_ONLY';ET.SubElement(d,'defaultValue').text='false'
ET.SubElement(properties,'org.jenkinsci.plugins.workflow.job.properties.DisableConcurrentBuildsJobProperty')
definition=ET.SubElement(job,'definition',{'class':'org.jenkinsci.plugins.workflow.cps.CpsFlowDefinition','plugin':'workflow-cps'});ET.SubElement(definition,'script').text=script;ET.SubElement(definition,'sandbox').text='true'
ET.SubElement(job,'triggers');ET.SubElement(job,'disabled').text='false'
ET.ElementTree(job).write(out/'config.xml',encoding='utf-8',xml_declaration=True)
print(f'Rendered job for {len(targets)} workloads into {out}')
