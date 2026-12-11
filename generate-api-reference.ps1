$specPath = "F:\Agent\kilo\workspace\OpsMesh\docs\api\openapi.yaml"
$outputPath = "F:\Agent\kilo\workspace\OpsMesh\docs\api-reference-generated.md"

# Parse YAML
$spec = Get-Content $specPath -Raw | ConvertFrom-Yaml

# Build markdown
$md = @()
$md += "# OpsMesh Control Plane API Reference (Auto-Generated)"
$md += ""
$md += "**Generated from**: `docs/api/openapi.yaml`"
$md += "**Generated at**: $(Get-Date -Format 'yyyy-MM-dd HH:mm:ss')"
$md += "**OpenAPI Version**: $($spec.openapi)"
$md += ""
$md += "## API Info"
$md += ""
$md += "- **Title**: $($spec.info.title)"
$md += "- **Version**: $($spec.info.version)"
$md += "- **Description**: $($spec.info.description.Trim())"
$md += ""
if ($spec.info.contact) {
    $md += "- **Contact**: $($spec.info.contact.name) <$($spec.info.contact.email)>"
    $md += ""
}
$md += "## Servers"
$md += ""
foreach ($server in $spec.servers) {
    $md += "- **$($server.description)**: `$($server.url)`"
}
$md += ""
$md += "## Tags"
$md += ""
foreach ($tag in $spec.tags) {
    $md += "- **$($tag.name)**: $($tag.description)"
}
$md += ""
$md += "---"
$md += ""
$md += "## Endpoints"
$md += ""

# Process paths
$paths = $spec.paths
$pathKeys = $paths.PSObject.Properties.Name | Sort-Object

foreach ($path in $pathKeys) {
    $pathItem = $paths.$path
    $methods = $pathItem.PSObject.Properties.Name | Where-Object { $_ -in @('get','post','put','delete','patch','head','options','trace') }
    
    foreach ($method in $methods) {
        $op = $pathItem.$method
        $md += "### $($method.ToUpper()) $path"
        $md += ""
        
        if ($op.summary) { $md += "**Summary**: $($op.summary)" }
        if ($op.description) { $md += "**Description**: $($op.description)" }
        if ($op.operationId) { $md += "**Operation ID**: $($op.operationId)" }
        if ($op.tags) { $md += "**Tags**: $($op.tags -join ', ')" }
        
        # Security
        if ($op.security) {
            $sec = $op.security | ForEach-Object { $_.PSObject.Properties.Name -join '' } | Select-Object -Unique
            $md += "**Security**: $($sec -join ', ')"
        }
        
        # Parameters
        if ($op.parameters) {
            $md += ""
            $md += "#### Parameters"
            $md += ""
            $md += "| Name | In | Required | Type | Description |"
            $md += "|------|----|----------|------|-------------|"
            foreach ($param in $op.parameters) {
                if ($param.'$ref') {
                    $md += "| (ref: $($param.'$ref')) | | | | |"
                } else {
                    $req = if ($param.required) { 'Yes' } else { 'No' }
                    $schemaType = $param.schema.type
                    if (-not $schemaType -and $param.schema.'$ref') { $schemaType = "ref: $($param.schema.'$ref')" }
                    $md += "| $($param.name) | $($param.in) | $req | $schemaType | $($param.description) |"
                }
            }
        }
        
        # Request Body
        if ($op.requestBody) {
            $md += ""
            $md += "#### Request Body"
            $md += ""
            if ($op.requestBody.description) { $md += $op.requestBody.description }
            $md += ""
            $md += "Content-Type: application/json"
            $md += ""
            if ($op.requestBody.content.'application/json'.schema) {
                $schema = $op.requestBody.content.'application/json'.schema
                if ($schema.'$ref') {
                    $md += "**Schema**: `$($schema.'$ref')`"
                } elseif ($schema.type) {
                    $md += "**Schema**: $($schema.type)"
                    if ($schema.properties) {
                        $md += ""
                        $md += "| Property | Type | Required | Description |"
                        $md += "|----------|------|----------|-------------|"
                        $required = $schema.required @()
                        foreach ($propName in $schema.properties.PSObject.Properties.Name) {
                            $prop = $schema.properties.$propName
                            $isReq = if ($required -contains $propName) { 'Yes' } else { 'No' }
                            $propType = $prop.type
                            if (-not $propType -and $prop.'$ref') { $propType = "ref: $($prop.'$ref')" }
                            $md += "| $propName | $propType | $isReq | $($prop.description) |"
                        }
                    }
                }
            }
        }
        
        # Responses
        if ($op.responses) {
            $md += ""
            $md += "#### Responses"
            $md += ""
            foreach ($statusCode in $op.responses.PSObject.Properties.Name) {
                $resp = $op.responses.$statusCode
                $md += "**$statusCode**: $($resp.description)"
                if ($resp.content) {
                    foreach ($contentType in $resp.content.PSObject.Properties.Name) {
                        $md += "  - Content-Type: $contentType"
                        $schema = $resp.content.$contentType.schema
                        if ($schema) {
                            if ($schema.'$ref') {
                                $md += "  - Schema: `$($schema.'$ref')`"
                            } elseif ($schema.type) {
                                $md += "  - Type: $($schema.type)"
                            }
                        }
                    }
                }
                if ($resp.headers) {
                    $md += "  - Headers: $($resp.headers.PSObject.Properties.Name -join ', ')"
                }
            }
        }
        
        $md += ""
        $md += "---"
        $md += ""
    }
}

# Components/Schemas
if ($spec.components.schemas) {
    $md += "## Schemas"
    $md += ""
    $schemaKeys = $spec.components.schemas.PSObject.Properties.Name | Sort-Object
    foreach ($schemaName in $schemaKeys) {
        $schema = $spec.components.schemas.$schemaName
        $md += "### $schemaName"
        $md += ""
        if ($schema.description) { $md += "$($schema.description)" }
        if ($schema.type) {
            $md += "**Type**: $($schema.type)"
            if ($schema.properties) {
                $md += ""
                $md += "| Property | Type | Required | Description |"
                $md += "|----------|------|----------|-------------|"
                $required = @()
                if ($schema.required) { $required = $schema.required }
                foreach ($propName in $schema.properties.PSObject.Properties.Name) {
                    $prop = $schema.properties.$propName
                    $isReq = if ($required -contains $propName) { 'Yes' } else { 'No' }
                    $propType = $prop.type
                    if (-not $propType -and $prop.'$ref') { $propType = "ref: $($prop.'$ref')" }
                    if (-not $propType -and $prop.items) { $propType = "array of $($prop.items.type)" }
                    $md += "| $propName | $propType | $isReq | $($prop.description) |"
                }
            }
        } elseif ($schema.'$ref') {
            $md += "**Reference**: `$($schema.'$ref')`"
        }
        $md += ""
        $md += "---"
        $md += ""
    }
}

# Write output
$md -join "`n" | Set-Content -Path $outputPath -Encoding UTF8
Write-Host "Generated: $outputPath"
Write-Host "Size: $(Get-Item $outputPath).Length bytes"