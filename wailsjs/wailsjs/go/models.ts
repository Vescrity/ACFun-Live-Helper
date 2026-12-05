export namespace main {
	
	export class SystemStatsResult {
	    cpu: number;
	    memory: number;
	
	    static createFrom(source: any = {}) {
	        return new SystemStatsResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.cpu = source["cpu"];
	        this.memory = source["memory"];
	    }
	}
	export class TTSVoice {
	    name: string;
	    displayName: string;
	    lang: string;
	    provider: string;
	
	    static createFrom(source: any = {}) {
	        return new TTSVoice(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.displayName = source["displayName"];
	        this.lang = source["lang"];
	        this.provider = source["provider"];
	    }
	}

}
