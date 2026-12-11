#!/usr/bin/env python3
"""Generate API reference markdown from OpenAPI spec."""
import yaml
import sys
from pathlib import Path

spec_path = Path("F:/Agent/kilo/workspace/OpsMesh/docs/api/openapi.yaml")
output_path = Path("F:/Agent/kilo/workspace/OpsMesh/docs/api-reference-generated.md")

with open(spec_path, 'r', encoding='utf-8') as f:
    spec = yaml.safe_load(f)

md_lines = []

md_lines.append("# OpsMesh Control Plane API Reference (Auto-Generated)")
md_lines.append("")
md_lines.append(f"**Generated from**: `docs/api/openapi.yaml`")
md_lines.append(f"**Generated at**: {__import__('datetime').datetime.now().strftime('%Y-%m-%d %H:%M:%S')}")
md_lines.append(f"**OpenAPI Version**: {spec.get('openapi', 'unknown')}")
md_lines.append("")

info = spec.get('info', {})
md_lines.append("## API Info")
md_lines.append("")
md_lines.append(f"- **Title**: {info.get('title', 'Unknown')}")
md_lines.append(f"- **Version**: {info.get('version', 'Unknown')}")
md_lines.append(f"- **Description**: {info.get('description', '').strip()}")
md_lines.append("")
contact = info.get('contact', {})
if contact:
    md_lines.append(f"- **Contact**: {contact.get('name', '')} <{contact.get('email', '')}>")
    md_lines.append("")

md_lines.append("## Servers")
md_lines.append("")
for server in spec.get('servers', []):
    md_lines.append(f"- **{server.get('description', '')}**: `{server.get('url', '')}`")
md_lines.append("")

md_lines.append("## Tags")
md_lines.append("")
for tag in spec.get('tags', []):
    md_lines.append(f"- **{tag.get('name', '')}**: {tag.get('description', '')}")
md_lines.append("")

md_lines.append("---")
md_lines.append("")
md_lines.append("## Endpoints")
md_lines.append("")

paths = spec.get('paths', {})
for path in sorted(paths.keys()):
    path_item = paths[path]
    methods = [m for m in path_item.keys() if m in ['get', 'post', 'put', 'delete', 'patch', 'head', 'options', 'trace']]
    
    for method in methods:
        op = path_item[method]
        md_lines.append(f"### {method.upper()} {path}")
        md_lines.append("")
        
        if op.get('summary'):
            md_lines.append(f"**Summary**: {op['summary']}")
        if op.get('description'):
            md_lines.append(f"**Description**: {op['description']}")
        if op.get('operationId'):
            md_lines.append(f"**Operation ID**: {op['operationId']}")
        if op.get('tags'):
            md_lines.append(f"**Tags**: {', '.join(op['tags'])}")
        
        # Security
        if op.get('security'):
            sec_names = []
            for sec in op['security']:
                sec_names.extend(sec.keys())
            md_lines.append(f"**Security**: {', '.join(set(sec_names))}")
        
        # Parameters
        if op.get('parameters'):
            md_lines.append("")
            md_lines.append("#### Parameters")
            md_lines.append("")
            md_lines.append("| Name | In | Required | Type | Description |")
            md_lines.append("|------|----|----------|------|-------------|")
            for param in op['parameters']:
                if '$ref' in param:
                    md_lines.append(f"| (ref: {param['$ref']}) | | | | |")
                else:
                    req = 'Yes' if param.get('required', False) else 'No'
                    schema = param.get('schema', {})
                    schema_type = schema.get('type', '')
                    if not schema_type and schema.get('$ref'):
                        schema_type = f"ref: {schema['$ref']}"
                    desc = param.get('description', '')
                    md_lines.append(f"| {param.get('name', '')} | {param.get('in', '')} | {req} | {schema_type} | {desc} |")
        
        # Request Body
        if op.get('requestBody'):
            rb = op['requestBody']
            md_lines.append("")
            md_lines.append("#### Request Body")
            md_lines.append("")
            if rb.get('description'):
                md_lines.append(rb['description'])
            md_lines.append("")
            md_lines.append("Content-Type: application/json")
            md_lines.append("")
            
            content = rb.get('content', {})
            json_content = content.get('application/json', {})
            schema = json_content.get('schema', {})
            
            if schema.get('$ref'):
                md_lines.append(f"**Schema**: `{schema['$ref']}`")
            elif schema.get('type'):
                md_lines.append(f"**Schema**: {schema['type']}")
                if schema.get('properties'):
                    md_lines.append("")
                    md_lines.append("| Property | Type | Required | Description |")
                    md_lines.append("|----------|------|----------|-------------|")
                    required = schema.get('required', [])
                    for prop_name, prop in schema['properties'].items():
                        is_req = 'Yes' if prop_name in required else 'No'
                        prop_type = prop.get('type', '')
                        if not prop_type and prop.get('$ref'):
                            prop_type = f"ref: {prop['$ref']}"
                        if not prop_type and prop.get('items'):
                            prop_type = f"array of {prop['items'].get('type', 'object')}"
                        md_lines.append(f"| {prop_name} | {prop_type} | {is_req} | {prop.get('description', '')} |")
        
        # Responses
        if op.get('responses'):
            md_lines.append("")
            md_lines.append("#### Responses")
            md_lines.append("")
            for status_code, resp in op['responses'].items():
                md_lines.append(f"**{status_code}**: {resp.get('description', '')}")
                if resp.get('content'):
                    for content_type, content_spec in resp['content'].items():
                        md_lines.append(f"  - Content-Type: {content_type}")
                        schema = content_spec.get('schema', {})
                        if schema:
                            if schema.get('$ref'):
                                md_lines.append(f"  - Schema: `{schema['$ref']}`")
                            elif schema.get('type'):
                                md_lines.append(f"  - Type: {schema['type']}")
                if resp.get('headers'):
                    md_lines.append(f"  - Headers: {', '.join(resp['headers'].keys())}")
        
        md_lines.append("")
        md_lines.append("---")
        md_lines.append("")

# Components/Schemas
if spec.get('components', {}).get('schemas'):
    md_lines.append("## Schemas")
    md_lines.append("")
    for schema_name in sorted(spec['components']['schemas'].keys()):
        schema = spec['components']['schemas'][schema_name]
        md_lines.append(f"### {schema_name}")
        md_lines.append("")
        if schema.get('description'):
            md_lines.append(schema['description'])
        if schema.get('type'):
            md_lines.append(f"**Type**: {schema['type']}")
            if schema.get('properties'):
                md_lines.append("")
                md_lines.append("| Property | Type | Required | Description |")
                md_lines.append("|----------|------|----------|-------------|")
                required = schema.get('required', [])
                for prop_name, prop in schema['properties'].items():
                    is_req = 'Yes' if prop_name in required else 'No'
                    prop_type = prop.get('type', '')
                    if not prop_type and prop.get('$ref'):
                        prop_type = f"ref: {prop['$ref']}"
                    if not prop_type and prop.get('items'):
                        prop_type = f"array of {prop['items'].get('type', 'object')}"
                    md_lines.append(f"| {prop_name} | {prop_type} | {is_req} | {prop.get('description', '')} |")
        elif schema.get('$ref'):
            md_lines.append(f"**Reference**: `{schema['$ref']}`")
        md_lines.append("")
        md_lines.append("---")
        md_lines.append("")

# Write output
with open(output_path, 'w', encoding='utf-8') as f:
    f.write('\n'.join(md_lines))

print(f"Generated: {output_path}")
print(f"Size: {output_path.stat().st_size} bytes")