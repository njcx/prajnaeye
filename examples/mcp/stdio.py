"""Minimal newline-delimited MCP server for these examples."""
import json
import sys


def serve(tool, call):
    for line in sys.stdin.buffer:
        response = {"jsonrpc": "2.0", "id": None}
        try:
            request = json.loads(line)
        except (ValueError, UnicodeError):
            response["error"] = {"code": -32700, "message": "Parse error"}
        else:
            if (not isinstance(request, dict) or request.get("jsonrpc") != "2.0"
                    or not isinstance(request.get("method"), str)):
                response["error"] = {"code": -32600, "message": "Invalid request"}
            elif "id" not in request:
                continue  # Notifications never receive a response.
            else:
                response["id"] = request["id"]
                method = request["method"]
                if method == "initialize":
                    response["result"] = {"protocolVersion": "2024-11-05",
                                          "capabilities": {"tools": {}},
                                          "serverInfo": {"name": tool["name"], "version": "1.0.0"}}
                elif method == "ping":
                    response["result"] = {}
                elif method == "tools/list":
                    response["result"] = {"tools": [tool]}
                elif method == "tools/call":
                    params = request.get("params")
                    if not isinstance(params, dict) or params.get("name") != tool["name"]:
                        response["error"] = {"code": -32602, "message": "Unknown or missing tool name"}
                    else:
                        args = params.get("arguments", {})
                        try:
                            if not isinstance(args, dict):
                                raise ValueError("arguments must be an object")
                            text, failed = json.dumps(call(args), ensure_ascii=False), False
                        except (ValueError, RuntimeError) as exc:
                            text, failed = str(exc), True
                        response["result"] = {"content": [{"type": "text", "text": text}],
                                              "isError": failed}
                else:
                    response["error"] = {"code": -32601, "message": "Method not found"}
        print(json.dumps(response), flush=True)
